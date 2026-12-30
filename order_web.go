package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

func (h *helpRequest) deskWeb(op string) M {
	q := h.r.URL.Query()
	shop := q.Get("shop")
	if shop != "" {
		check(h.deskAllowed(shop), 403, "该店未开放")
	}
	if op == "register" && h.r.Method == "POST" {
		return h.registerDesk()
	}
	check(h.r.Method == "GET", 400, "请求方法错误")
	switch op {
	case "orders":
		return h.orderList(shop)
	case "detail":
		n := q.Get("number")
		check(h.deskAllowed(shop) && deskNumber(shop, n), 404, "订单不可用")
		return h.orderDetail(shop, n)
	}
	panic(fault{404, "路径不存在"})
}

// Register a confirmed order or map a manually verified legacy conversation.
// This does not grant project write access or mutate the old PC binding.
func (h *helpRequest) registerDesk() M {
	in := h.data
	n, shop := str(in, "number"), str(in, "shop")
	check(h.deskAllowed(shop) && h.cfg.Shops[shop] == "open", 403, "该店不可登记")
	check(deskNumber(shop, n) && nonempty(str(in, "source"), 160), 422, "请核对完整订单编号和来源依据")
	cid := str(in, "chat")
	alias := ""
	if cid != "" {
		h.load(cid)
		v := h.chat.Public
		check(h.Shop == shop && v["binding"] == "verified" && num(v, "binding_revision") == num(in, "binding") && v["test"] == h.test, 409, "请先核实当前会话")
		alias = str(v, "legacy_ref")
		if alias == "" {
			check(h.linkNumber(v) == n, 409, "正式单号不一致")
		} else {
			var conflict bool
			must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_alias WHERE shop=? AND (alias=? OR (chat=? AND binding=?)) AND (number<>? OR chat<>? OR binding<>?))", shop, alias, cid, v["binding_revision"], n, cid, v["binding_revision"]).Scan(&conflict))
			check(!conflict, 409, "旧编号已被关联，需人工核对")
			execSQL(h.tx, "INSERT OR IGNORE INTO od_alias VALUES(?,?,?,?,?,?,?,?)", shop, alias, n, cid, v["binding_revision"], in["source"], h.ID, now())
		}
		execSQL(h.tx, "INSERT OR IGNORE INTO od_dirty VALUES(?)", cid)
	}
	execSQL(h.tx, "INSERT OR IGNORE INTO od_orders(shop,number) VALUES(?,?)", shop, n)
	execSQL(h.tx, "INSERT INTO history(chat,actor,op,stamp,doc) VALUES(?,?,?,?,?)", cid, h.ID, "desk.register", now(), encode(M{"shop": shop, "number": n, "alias": alias, "source": in["source"]}))
	h.refreshDesk()
	h.updateOrder(shop, n)
	return M{"number": n, "shop": shop}
}

func (h *helpRequest) orderList(shop string) M {
	q := h.r.URL.Query()
	page := integer(q.Get("page"), 0, 0, 1000000)
	const size = 32
	filter := q.Get("filter")
	term := strings.TrimSpace(q.Get("q"))
	check(len(term) <= 240, 400, "搜索内容过长")
	shops := h.app.deskShops()
	if shop != "" {
		shops = []string{shop}
	}
	args := []any{shops[0], shops[len(shops)-1]}
	pending := ` FROM od_links l LEFT JOIN od_orders o ON o.shop=l.shop AND o.number=l.number
 WHERE l.shop IN (?,?) AND l.available=1 AND o.number IS NULL`
	// Search in the pending list without turning unverified numbers into order links.
	pendingArgs := append([]any{}, args...)
	if filter == "pending" && term != "" {
		pending += " AND EXISTS(SELECT 1 FROM chats c WHERE c.id=l.chat AND (instr(upper(coalesce(NULLIF(l.number,''), json_extract(cast(c.doc as text),'$.Hint'),'')),upper(?))>0 OR instr(upper(coalesce(json_extract(cast(c.doc as text),'$.Public.legacy_ref'),'')),upper(?))>0))"
		pendingArgs = append(pendingArgs, term, term)
	}
	var waiting int
	must(h.tx.QueryRow("SELECT count(*)"+pending, pendingArgs...).Scan(&waiting))
	where := " FROM od_orders o WHERE o.shop IN (?,?)"
	if term != "" {
		where += ` AND (instr(upper(o.number),upper(?))>0 OR (o.shop='branch02' AND '分店02-'||o.number=upper(?))
   OR EXISTS(SELECT 1 FROM od_alias a JOIN od_links l ON l.chat=a.chat AND l.binding=a.binding AND l.number=a.number
   WHERE a.shop=o.shop AND a.number=o.number AND upper(a.alias)=upper(?)))`
		args = append(args, term, term, term)
	}
	var total, follow, active, care, verify, history, unread int
	must(h.tx.QueryRow(`SELECT count(*),count(CASE WHEN follow THEN 1 END),count(CASE WHEN active THEN 1 END),
 count(CASE WHEN care THEN 1 END),count(CASE WHEN verify THEN 1 END),count(CASE WHEN closed THEN 1 END),count(CASE WHEN unread>0 THEN 1 END)`+where, args...).Scan(&total, &follow, &active, &care, &verify, &history, &unread))
	counts := map[string]int{"all": total, "follow": follow, "active": active, "care": care, "verify": verify, "closed": history, "unread": unread, "pending": waiting}
	_, known := counts[filter]
	check(known, 400, "筛选条件错误")
	list := []M{}
	if filter == "pending" {
		rows := rowsOf(h.tx, `SELECT l.chat,l.shop,l.stamp,l.binding,l.number,(SELECT doc FROM chats WHERE id=l.chat)`+pending+" ORDER BY l.stamp DESC,l.chat LIMIT ? OFFSET ?", append(pendingArgs, size, page*size)...)
		defer rows.Close()
		for rows.Next() {
			var cid, store, at, n string
			var binding int
			var b []byte
			var d dialogue
			must(rows.Scan(&cid, &store, &at, &binding, &n, &b))
			must(json.Unmarshal(b, &d))
			v := d.Public
			if v["binding"] == "frozen" {
				continue
			}
			item := M{"id": cid, "shop": store, "stamp": at, "binding": binding, "status": v["binding"], "unread": d.Unread, "number": n, "alias": v["legacy_ref"]}
			if v["binding"] == "pending" && d.Hint != "" {
				item["hint"] = d.Hint
				if d.TypedOrder {
					var present bool
					must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_orders WHERE shop=? AND number=?)", store, d.Hint).Scan(&present))
					var initial, total int
					must(h.app.db.QueryRow("SELECT count(CASE WHEN cast(batch AS INTEGER)=1 THEN 1 END),count(*) FROM subs WHERE shop=? AND okey=?", store, orderKey(store, d.Hint)).Scan(&initial, &total))
					switch {
					case initial > 1:
						item["match"] = "multiple"
					case present || initial == 1:
						item["match"] = "exact"
					case total > 0:
						item["match"] = "partial"
					default:
						item["match"] = "unknown"
					}
				}
			}
			list = append(list, item)
		}
		must(rows.Err())
	} else {
		if filter != "all" {
			where += " AND o." + filter + ">0"
		}
		rows := rowsOf(h.tx, "SELECT shop,number,stamp,unread,follow,verify,summary"+where+" ORDER BY stamp DESC,shop,number LIMIT ? OFFSET ?", append(args, size, page*size)...)
		defer rows.Close()
		for rows.Next() {
			var store, n, stamp string
			var unread int
			var follow, verify bool
			var b []byte
			must(rows.Scan(&store, &n, &stamp, &unread, &follow, &verify, &b))
			item := M{}
			if b != nil {
				item = unpack(b)
			}
			item["shop"], item["number"], item["stamp"], item["key"] = store, n, stamp, orderKey(store, n)
			item["unread"], item["follow"], item["verify"] = unread, follow, verify
			list = append(list, item)
		}
		must(rows.Err())
	}
	return M{"items": list, "counts": counts, "test": h.test, "more": (page+1)*size < counts[filter], "at": now()}
}

func (h *helpRequest) orderDetail(shop, n string) M {
	q := h.r.URL.Query()
	cid := q.Get("chat")
	var exists bool
	must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_orders WHERE shop=? AND number=?)", shop, n).Scan(&exists))
	check(exists, 404, "订单不存在")
	chats := h.orderChats(shop, n)
	if cid == "" && len(chats) == 1 {
		cid = str(chats[0].Public, "conversation_id")
	}
	list := []M{}
	var selected *dialogue
	deliveryReview := false
	var lastFeed, lastRevision int64
	for _, d := range chats {
		v := d.Public
		check(h.linkNumber(v) == n && v["shop_id"] == shop, 409, "归属有变化")
		deliveryReview = deliveryReview || h.deliveryNeedsReview(v)
		id := str(v, "conversation_id")
		list = append(list, M{"id": id, "unit": v["unit"], "binding": v["binding_revision"], "unread": d.Unread, "alias": v["legacy_ref"]})
		if cid == id {
			selected = d
		}
		lastFeed = max(lastFeed, seq(h.lastEvent(id)))
	}
	check(cid == "" || selected != nil, 409, "会话归属有变化")
	must(h.tx.QueryRow("SELECT coalesce(max(revision),0) FROM od_events WHERE shop=? AND number=?", shop, n).Scan(&lastRevision))
	out := M{"shop": shop, "number": n, "key": orderKey(shop, n), "chats": list, "chat": cid, "at": now(), "readonly": h.cfg.Shops[shop] == "readonly"}
	if selected != nil {
		v := selected.Public
		check(q.Get("binding") == "" || q.Get("binding") == fmt.Sprint(v["binding_revision"]), 409, "绑定已变化")
		out["binding"], out["unit"], out["revision"] = v["binding_revision"], v["unit"], v["revision"]
		out["inbound"], out["read"] = v["last_inbound_seq"], v["merchant_read_seq"]
		out["needs_review"], out["requested"], out["urgent"] = selected.NeedsReview, selected.Requested, selected.Urgent
		out["context"] = v["context"]
		out["fresh"] = h.fresh(obj(v, "context"))
		if selected.Expires > now() {
			out["holder"] = true
			out["expires"] = selected.Expires
			if selected.Owner == h.ID {
				out["lease"] = selected.Lease
			}
		}
	}
	out["delivery_review"] = deliveryReview
	tag := digest(encode([]any{shop, n, list, cid, lastFeed, lastRevision, out["lease"], out["holder"], out["fresh"], deliveryReview}))
	if q.Get("since") == tag {
		return M{"idle": true, "at": now()}
	}
	out["tag"] = tag
	state := h.deskState(shop, n)
	out["state"] = state
	tickets := []M{}
	for _, d := range chats {
		v := d.Public
		for _, id := range arr(v, "case_ids") {
			k := unpack(one(h.tx, "SELECT doc FROM tickets WHERE chat=? AND id=? ORDER BY rev DESC LIMIT 1", v["conversation_id"], id))
			if k["state"] == "closed" {
				continue
			}
			tickets = append(tickets, M{"chat": v["conversation_id"], "title": k["title"], "unit": k["unit"], "state": k["state"], "changed": k["state"] == "frozen" && (k["seen_inbound_seq"] != v["last_inbound_seq"] || d.NeedsReview)})
		}
	}
	out["cases"] = tickets
	out["items"], out["before"] = h.timeline(shop, n, cid)
	return out
}

// A withdrawal or rollback is a reason to recheck, never a new send event.
func (h *helpRequest) deliveryNeedsReview(v M) bool {
	ctx := obj(v, "context")
	for _, key := range []string{"owner_version", "sent_version", "verified_version"} {
		fact := obj(ctx, key)
		ref := str(fact, "delivery_id")
		if ref == "" {
			continue
		}
		c := h.app.center
		if c == nil || (!h.test && c.Delivery.Mode != "live") {
			return true
		}
		var b []byte
		var d delivery
		if c.db.QueryRow("SELECT doc FROM deliveries WHERE id=? AND store=? AND okey=? AND test=?", ref, v["shop_id"], v["order_key"], h.test).Scan(&b) != nil ||
			json.Unmarshal(b, &d) != nil || d.Revoked || (str(fact, "version_id") != "" && d.Current != fact["version_id"]) {
			return true
		}
	}
	return false
}

func (h *helpRequest) timeline(shop, n, cid string) ([]M, string) {
	q := h.r.URL.Query()
	filter := q.Get("view")
	check(filter == "all" || filter == "talk" || filter == "care" || filter == "work", 400, "时间线筛选无效")
	// Apply the page boundary to both streams, then fetch payloads for the
	// visible page only. seq belongs to its own stream, never a client clock.
	query := `SELECT at,src,num,chat,kind,object,rev FROM (
 SELECT coalesce(r.stamp,f.stamp) at,1 src,f.seq num,f.chat chat,f.type kind,f.object object,f.rev rev
 FROM od_links l JOIN feed f ON f.chat=l.chat
 LEFT JOIN od_receipts r ON r.chat=f.chat AND r.sub=f.object
 WHERE l.shop=? AND l.number=? AND (?='' OR f.chat=?) AND f.type IN ('message.created','case.changed','submission.linked')
 UNION ALL SELECT happened,2,seq,'',kind,eid,revision FROM od_events WHERE shop=? AND number=?
 ) WHERE 1=1`
	args := []any{shop, n, cid, cid, shop, n}
	switch filter {
	case "talk":
		query += " AND kind='message.created'"
	case "care":
		query += " AND kind IN ('case.changed','aftercare')"
	case "work":
		query += " AND kind NOT IN ('message.created','case.changed','aftercare')"
	}
	if b := q.Get("before"); b != "" {
		parts := strings.Split(b, "|")
		check(len(parts) == 3, 400, "分页错误")
		query += " AND (at,src,num)<(?,?,?)"
		args = append(args, parts[0], seq(parts[1]), seq(parts[2]))
	}
	rows := rowsOf(h.tx, query+" ORDER BY at DESC,src DESC,num DESC LIMIT 51", args...)
	defer rows.Close()
	list := []M{}
	before := ""
	anchor := ""
	for rows.Next() {
		if len(list) == 50 {
			before = anchor
			break
		}
		var at, chat, kind, object string
		var src, rev int
		var index int64
		must(rows.Scan(&at, &src, &index, &chat, &kind, &object, &rev))
		anchor = fmt.Sprintf("%s|%d|%d", at, src, index)
		item := M{"at": at, "kind": kind, "chat": chat, "rev": rev, "id": object}
		switch kind {
		case "message.created":
			m := unpack(one(h.tx, "SELECT doc FROM messages WHERE id=? AND chat=?", object, chat))
			item["message"] = m
			if m["sender"] == "merchant" {
				var actor string
				err := h.tx.QueryRow("SELECT actor FROM history WHERE chat=? AND op='message' AND doc=? LIMIT 1", chat, encode(object)).Scan(&actor)
				if err == nil {
					item["actor"] = actor[:min(12, len(actor))]
				} else if err != sql.ErrNoRows {
					must(err)
				}
			}
			item["at"] = m["received_at"]
			if ref := str(m, "reply_to"); ref != "" {
				var b []byte
				err := h.tx.QueryRow("SELECT doc FROM messages WHERE id=? AND chat=?", ref, chat).Scan(&b)
				if err == nil {
					refMsg := unpack(b)
					t := []rune(str(refMsg, "text"))
					item["quote"] = M{"seq": refMsg["seq"], "text": string(t[:min(100, len(t))])}
				} else if err != sql.ErrNoRows {
					must(err)
				}
			}
		case "case.changed":
			m := unpack(one(h.tx, "SELECT doc FROM tickets WHERE chat=? AND id=? AND rev=?", chat, object, rev))
			item["title"], item["state"], item["unit"] = m["title"], m["state"], m["unit"]
		case "submission.linked":
			var batch string
			err := h.tx.QueryRow("SELECT batch FROM od_receipts WHERE chat=? AND sub=?", chat, object).Scan(&batch)
			if err == nil {
				item["batch"] = batch
			} else if err == sql.ErrNoRows {
				item["recorded"] = true
			} else {
				must(err)
			}
		default:
			m := unpack(one(h.tx, "SELECT doc FROM od_events WHERE seq=? AND shop=? AND number=?", index, shop, n))
			item["unit"], item["version"], item["part"] = m["unit_id"], m["version_id"], m["part_id"]
		}
		list = append(list, item)
	}
	must(rows.Err())
	return list, before
}
