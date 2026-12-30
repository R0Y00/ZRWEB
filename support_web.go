package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func (h *helpRequest) cookie(cid, value string, age int) {
	http.SetCookie(h.w, &http.Cookie{Name: "zr_chat", Value: value, Path: "/help/" + cid + "/", MaxAge: age, HttpOnly: true, Secure: strings.HasPrefix(requestOrigin(h.r), "https:"), SameSite: http.SameSiteStrictMode})
}
func (h *helpRequest) newChat() {
	h.chat = &dialogue{Public: M{"conversation_id": id("conv_"), "shop_id": h.Shop, "test": h.test, "binding": "visitor", "binding_revision": 0, "revision": 1, "state": "open", "mode": "human_queue", "last_seq": "0", "last_inbound_seq": "0", "merchant_read_seq": "0", "customer_read_seq": "0", "case_ids": []any{}, "submission_ids": []any{}, "updated_at": now()}}
}
func (h *helpRequest) enter(op string) M {
	check(h.app.allow(h.r, "enter", 12), 429, "请稍后再试")
	in := h.data
	if op == "redeem" {
		code := strings.TrimSpace(str(in, "invite"))
		check(refPattern.MatchString(code), 410, "邀请失效")
		cid := str(in, "conversation_id")
		h.load(cid)
		d := h.chat
		check(d.Deadline > now() && equal(d.Invite, digest([]byte(code))) && d.Public["binding"] != "frozen", 410, "邀请失效")
		d.Invite = ""
		d.Deadline = ""
		h.bump("conversation.changed")
	} else {
		token := str(in, "entry")
		_, typed := in["order_no"]
		if typed {
			check(token != "" && str(in, "pickup") == "" && str(in, "submission_id") == "" && str(in, "nonce") == "", 422, "请只选一个咨询入口")
		}
		if pickup := str(in, "pickup"); pickup != "" {
			c := h.app.center
			check(c != nil, 404, "入口不可用")
			var b []byte
			check(c.db.QueryRow("SELECT doc FROM deliveries WHERE token=?", pickup).Scan(&b) == nil, 404, "入口不可用")
			var d delivery
			must(json.Unmarshal(b, &d))
			check(d.Test == h.test && (c.Delivery.Mode == "live" || d.Test), 404, "入口不可用")
			h.Shop = d.Shop
			h.newChat()
			if file := str(in, "file"); file != "" {
				cookie, e := h.r.Cookie("zr_seen")
				check(e == nil, 410, "请重新验证取件码")
				at, sig, _ := strings.Cut(cookie.Value, ".")
				check(d.Current == file && d.state() == "active" && at > later(-15*time.Minute) && equal(sig, c.mac("support|"+requestOrigin(h.r)+"|"+d.Token+"|"+file+"|"+strconv.Itoa(d.Rev)+"|"+at)), 410, "文件信息已变化，请重新验证")
				var vb []byte
				must(c.db.QueryRow("SELECT doc FROM versions WHERE id=? AND owner=?", file, d.ID).Scan(&vb))
				var ver version
				must(json.Unmarshal(vb, &ver))
				h.chat.Hint = d.Number
				h.chat.Package = d.Package
				h.chat.Delivery = d.ID
				h.chat.Version = file
				h.chat.VersionLabel = ver.Label
				h.chat.Displayed = at
				h.chat.Public["binding"] = "pending"
			}
		} else {
			check(h.app.db.QueryRow("SELECT id FROM shops WHERE token=? AND active=1", token).Scan(&h.Shop) == nil, 404, "入口不可用")
			h.newChat()
			if sid := str(in, "submission_id"); sid != "" {
				// Only the original browser knows the random submission nonce.
				check(h.app.db.QueryRow("SELECT number FROM subs WHERE id=? AND shop=? AND nonce=?", sid, h.Shop, str(in, "nonce")).Scan(&h.chat.Hint) == nil, 403, "请从本次回执继续咨询")
				h.chat.Public["submission_ids"] = []any{sid}
				h.chat.Public["binding"] = "pending"
				h.event("submission.linked", sid, 1)
			} else if typed {
				// A typed number is a routing hint, never proof of identity. Do not
				// look up the order or attach any receipt in this visitor request.
				no := strings.ToUpper(strings.TrimSpace(str(in, "order_no")))
				check(deskNumber(h.Shop, no) && no != "01" && no != "02" && no != "03", 422, "请填写商家给的完整订单号，不能填提交批次")
				h.chat.Hint, h.chat.TypedOrder = no, true
				h.chat.Public["binding"] = "pending"
			}
		}
		check(h.cfg.Shops[h.Shop] == "open", 403, "本店暂不接受新咨询")
		h.event("conversation.changed", str(h.chat.Public, "conversation_id"), 1)
	}
	check(h.cfg.Shops[h.Shop] != "readonly", 403, "店铺暂停服务")
	d := h.chat
	cid := str(d.Public, "conversation_id")
	token := id("")
	d.Device = digest([]byte(token))
	d.Until = later(30 * 24 * time.Hour)
	h.cookie(cid, token, 30*86400)
	h.ID = "guest_" + d.Device
	h.record(op, nil)
	h.save()
	return M{"conversation_id": cid, "shop_id": h.Shop}
}
func (h *helpRequest) control(op string) M {
	v := h.chat.Public
	d := h.chat
	in := h.data
	cid := str(v, "conversation_id")
	if op == "logout" && h.visitor {
		d.Device = ""
		d.Invite = ""
		h.cookie(cid, "", -1)
		h.record("logout", nil)
		return M{"ok": true}
	}
	check(h.admin, 403, "仅限客服后台")
	h.revision(v)
	reason := str(in, "reason")
	out := M{"ok": true}
	switch op {
	case "verify":
		check(v["binding"] == "visitor" || v["binding"] == "pending", 409, "变更已核归属须先冻结并另开会话")
		check(nonempty(reason, 160) && nonempty(str(in, "unit"), 80) && packagePattern.MatchString(str(in, "package_key")), 422, "请核实客户、分包、单元及依据")
		if legacy := str(in, "legacy_ref"); legacy != "" {
			check(d.Hint == "" && refPattern.MatchString(legacy) && str(in, "order_no") == "", 422, "老单引用无效或与现有来源冲突")
			v["legacy_ref"] = legacy
		} else {
			no := str(in, "order_no")
			key := orderKey(h.Shop, no)
			check(key != "" && utf8.RuneCountInString(no) <= 48 && (d.Hint == "" || d.TypedOrder || orderKey(h.Shop, d.Hint) == key) && (d.Package == "" || d.Package == in["package_key"]), 422, "单号或分包不匹配")
			if d.TypedOrder && orderKey(h.Shop, d.Hint) != key {
				check(in["correct_hint"] == true, 422, "与客户填写的单号不同，须确认更正")
			}
			v["order_no"] = no
			v["order_key"] = key
		}
		v["binding"] = "verified"
		v["unit"] = in["unit"]
		v["package_key"] = in["package_key"]
		h.newBinding()
	case "freeze":
		check(nonempty(reason, 160), 422, "请记录冻结原因")
		v["binding"] = "frozen"
		delete(v, "order_no")
		delete(v, "order_key")
		delete(v, "legacy_ref")
		delete(v, "unit")
		delete(v, "package_key")
		d.Device = ""
		d.Until = ""
		d.PendingSince = ""
		h.newBinding()
	case "restore":
		check(v["binding"] == "frozen" && nonempty(reason, 160), 409, "须先冻结并核实换绑原因")
		h.record("replace", reason)
		h.newChat()
		h.chat.Public["binding"] = "pending"
		cid = str(h.chat.Public, "conversation_id")
		out["conversation_id"] = cid
		h.bump("binding.changed")
		fallthrough
	case "invite":
		check(nonempty(reason, 160), 422, "请记录原渠道核验依据")
		code := id("")
		h.chat.Invite = digest([]byte(code))
		h.chat.Deadline = later(15 * time.Minute)
		h.chat.Device = ""
		h.chat.Until = ""
		out["invite"] = cid + "." + code
		out["until"] = h.chat.Deadline
		h.bump("conversation.changed")
	case "takeover":
		if d.Lease != "" {
			h.release("takeover")
		}
		d.Owner = h.ID
		d.Operator = "web_staff"
		d.Lease = id("lease_")
		d.Expires = later(120 * time.Second)
		v["mode"] = "human"
		h.bump("conversation.changed")
	case "queue":
		h.release("queue")
		v["state"] = "open"
		if d.PendingSince == "" {
			d.PendingSince = now()
		}
	case "review":
		check(nonempty(reason, 160), 422, "请记录待核事项")
		d.NeedsReview = true
		h.bump("conversation.changed")
	case "note":
		check(nonempty(reason, 2000), 400, "请填写内部备注")
	case "resolve":
		check(nonempty(reason, 160), 422, "请说明核对结果")
		d.Requested = false
		d.NeedsReview = false
		d.Urgent = false
		d.PendingSince = ""
		h.bump("conversation.changed")
	case "state":
		check(in["state"] == "closed" || in["state"] == "waiting_customer" || in["state"] == "open", 400, "状态错误")
		if in["state"] == "closed" {
			check(!d.NeedsReview, 409, "请先核对新要求")
			h.release("closed")
			d.PendingSince = ""
		}
		v["state"] = in["state"]
		h.bump("conversation.changed")
	default:
		panic(fault{404, "无此操作"})
	}
	h.record(op, reason)
	return out
}
func (h *helpRequest) newBinding() {
	d := h.chat
	v := d.Public
	inc(v, "binding_revision")
	delete(v, "context")
	d.Invite = ""
	d.Deadline = ""
	if d.Lease != "" {
		h.release("binding")
	}
	execSQL(h.tx, "DELETE FROM bootstrap")
	h.bump("binding.changed")
}
func (h *helpRequest) lastEvent(cid string) string {
	var n int64
	if cid == "" {
		must(h.tx.QueryRow("SELECT coalesce(max(seq),0) FROM feed").Scan(&n))
	} else {
		must(h.tx.QueryRow("SELECT coalesce(max(seq),0) FROM feed WHERE chat=?", cid).Scan(&n))
	}
	return fmt.Sprint(n)
}
func (h *helpRequest) desk() M {
	q := h.r.URL.Query()
	cursor := h.lastEvent("")
	if cursor == q.Get("since") {
		return M{"idle": true, "cursor": cursor}
	}
	rows := rowsOf(h.tx, "SELECT doc FROM chats ORDER BY stamp DESC")
	defer rows.Close()
	items := []M{}
	waiting := 0
	oldest := ""
	for rows.Next() {
		var b []byte
		must(rows.Scan(&b))
		var d dialogue
		must(json.Unmarshal(b, &d))
		v := d.Public
		if d.PendingSince != "" {
			waiting++
			if oldest == "" || d.PendingSince < oldest {
				oldest = d.PendingSince
			}
		}
		if shop := q.Get("shop"); shop != "" && shop != v["shop_id"] {
			continue
		}
		if term := strings.TrimSpace(q.Get("q")); term != "" && !strings.HasSuffix(strings.ToUpper(str(v, "order_key")), strings.ToUpper(term)) && !strings.HasSuffix(strings.ToUpper(strings.TrimSpace(d.Hint)), strings.ToUpper(term)) && !containsID(arr(v, "submission_ids"), term) && term != v["legacy_ref"] && term != v["conversation_id"] {
			continue
		}
		filter := q.Get("filter")
		if filter != "" && !map[string]bool{"unread": d.Unread > 0, "queue": v["mode"] == "human_queue" && v["state"] != "closed", "waiting": v["state"] == "waiting_customer", "aftercare": d.Requested || len(arr(v, "case_ids")) > 0, "urgent": d.Urgent, "pending": v["binding"] != "verified", "closed": v["state"] == "closed", "review": d.NeedsReview}[filter] {
			continue
		}
		items = append(items, M{"id": v["conversation_id"], "shop": v["shop_id"], "binding": v["binding"], "key": v["order_key"], "hint": d.Hint, "typed_order": d.TypedOrder, "unit": v["unit"], "state": v["state"], "mode": v["mode"], "updated": v["updated_at"], "unread": d.Unread, "urgent": d.Urgent, "pending": d.NeedsReview, "requested": d.Requested})
	}
	must(rows.Err())
	rows.Close()
	stats := M{}
	for _, shop := range []string{"main", "branch02"} {
		var size, added, bytes int64
		var failures int
		t, _ := time.Parse(time.RFC3339, now()[:10]+"T00:00:00+08:00")
		must(h.tx.QueryRow("SELECT coalesce(sum(size),0),coalesce(sum(CASE WHEN a.stamp>=? THEN size END),0),count(CASE WHEN sha='' THEN 1 END) FROM attachments a JOIN chats c ON c.id=a.chat WHERE c.shop=?", t.Unix(), shop).Scan(&size, &added, &failures))
		must(h.tx.QueryRow("SELECT coalesce(sum(n),0) FROM downloads WHERE shop=?", shop).Scan(&bytes))
		stats[shop] = M{"reserved": size, "today": added, "outbound": bytes, "incomplete": failures}
	}
	return M{"items": items, "cursor": cursor, "test": h.test, "waiting": waiting, "oldest": oldest, "stats": stats, "quota": h.cfg.QuotaMiB * MiB}
}
func (h *helpRequest) thread() M {
	d := h.chat
	v := d.Public
	cid := str(v, "conversation_id")
	cursor := h.lastEvent(cid)
	if cursor == h.r.URL.Query().Get("since") {
		return M{"idle": true, "cursor": cursor}
	}
	out := h.messages()
	out["cursor"] = cursor
	out["shop"] = h.Shop
	out["state"] = v["state"]
	out["merchant_read_seq"] = v["merchant_read_seq"]
	out["customer_read_seq"] = v["customer_read_seq"]
	out["test"] = h.test
	out["supplement"] = v["binding"] == "verified" && v["order_key"] != nil
	out["binding_revision"] = v["binding_revision"]
	if out["supplement"] == true {
		out["order_no"] = v["order_no"]
	}
	var batch int
	receipts := []M{}
	for _, sid := range arr(v, "submission_ids") {
		var b, t string
		if h.app.db.QueryRow("SELECT batch,stamp FROM subs WHERE id=? AND shop=?", sid, h.Shop).Scan(&b, &t) == nil {
			n, _ := strconv.Atoi(b)
			batch = max(batch, n)
			receipts = append(receipts, M{"id": sid, "batch": b, "at": t})
		}
	}
	out["suggested"] = fmt.Sprintf("%02d", batch+1)
	out["receipts"] = receipts
	if h.visitor {
		if d.TypedOrder && v["binding"] == "pending" {
			out["entered_no"] = d.Hint
		}
		if d.VersionLabel != "" {
			out["display_label"] = d.VersionLabel
		}
		return out
	}
	out["chat"] = v
	out["hint"] = d.Hint
	out["typed_order"] = d.TypedOrder
	out["package"] = d.Package
	out["displayed"] = d.Displayed
	out["display_label"] = d.VersionLabel
	out["needs_review"] = d.NeedsReview
	out["requested"] = d.Requested
	out["urgent"] = d.Urgent
	out["fresh"] = h.fresh(obj(v, "context"))
	out["fresh_seconds"] = h.cfg.FreshSeconds
	out["holder"] = d.Operator
	out["expires"] = d.Expires
	if d.Owner == h.ID && d.Expires > now() {
		out["lease"] = d.Lease
	}
	cases := []M{}
	for _, k := range arr(v, "case_ids") {
		cases = append(cases, h.ticket(k.(string), 0))
	}
	out["cases"] = cases
	rows := rowsOf(h.tx, "SELECT stamp,op,actor,doc FROM history WHERE chat=? ORDER BY seq DESC LIMIT 100", cid)
	defer rows.Close()
	history := []M{}
	for rows.Next() {
		var t, k, a string
		var b []byte
		must(rows.Scan(&t, &k, &a, &b))
		var value any
		must(json.Unmarshal(b, &value))
		history = append(history, M{"at": t, "op": k, "actor": a[:min(12, len(a))], "detail": value})
	}
	must(rows.Err())
	rows.Close()
	out["history"] = history
	if c := h.app.center; c != nil && v["binding"] == "verified" && v["order_key"] != nil && (h.test || c.Delivery.Mode == "live") {
		var b []byte
		if c.db.QueryRow("SELECT doc FROM deliveries WHERE store=? AND okey=? AND package=? AND kind='final' AND test=?", h.Shop, v["order_key"], v["package_key"], h.test).Scan(&b) == nil {
			var item delivery
			if json.Unmarshal(b, &item) == nil && item.state() == "active" && c.db.QueryRow("SELECT doc FROM versions WHERE owner=? AND id=?", item.ID, item.Current).Scan(&b) == nil {
				var ver version
				if json.Unmarshal(b, &ver) == nil {
					out["available"] = M{"label": ver.Label, "id": item.ID, "at": item.Changed, "expires": item.Expires}
				}
			}
		}
	}
	return out
}
