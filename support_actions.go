package main

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"
)

func (h *helpRequest) messages() M {
	q := h.r.URL.Query()
	limit := integer(q.Get("limit"), 50, 1, 100)
	after := q.Get("after_seq")
	if after == "" {
		after = "0"
	}
	v := h.chat.Public
	end := str(v, "last_seq")
	if x := q.Get("through_seq"); x != "" {
		end = x
	}
	check(seq(after) <= seq(end) && seq(end) <= seq(str(v, "last_seq")), 400, "消息范围无效")
	rows := rowsOf(h.tx, "SELECT doc FROM messages WHERE chat=? AND seq>? AND seq<=? ORDER BY seq LIMIT ?", v["conversation_id"], seq(after), seq(end), limit+1)
	defer rows.Close()
	items := []M{}
	more := false
	for rows.Next() {
		if len(items) == limit {
			more = true
			break
		}
		var b []byte
		must(rows.Scan(&b))
		m := unpack(b)
		after = str(m, "seq")
		if h.visitor {
			delete(m, "client_message_id")
		}
		items = append(items, m)
	}
	must(rows.Err())
	return M{"items": items, "next_after_seq": after, "has_more": more}
}
func (h *helpRequest) release(reason string) {
	d := h.chat
	d.Lease = ""
	d.Operator = ""
	d.Expires = ""
	d.Owner = ""
	d.Public["mode"] = "human_queue"
	h.record(reason, nil)
	h.bump("conversation.changed")
}
func (h *helpRequest) revision(v M) {
	check(num(v, "revision") == num(h.data, "expected_revision") && h.data["expected_revision"] != nil, 409, "记录已变化，请刷新后重新核对")
}
func (h *helpRequest) activity(op string) M {
	d := h.chat
	v := d.Public
	cid := str(v, "conversation_id")
	in := h.data
	if !h.visitor || op == "read" {
		h.validate(obj(h.schemas, map[string]string{"messages": "Reply", "claim": "Claim", "read": "Read", "context": "Context"}[op]), in)
	}
	switch op {
	case "read":
		n := seq(str(in, "through_seq"))
		check(n <= seq(str(v, "last_seq")), 422, "已读位置超出范围")
		field := "merchant_read_seq"
		if h.visitor {
			field = "customer_read_seq"
		}
		if n > seq(str(v, field)) {
			v[field] = in["through_seq"]
			if !h.visitor {
				must(h.tx.QueryRow("SELECT count(*) FROM messages WHERE chat=? AND sender='customer' AND seq>?", cid, n).Scan(&d.Unread))
			}
			h.event("read.advanced", cid, num(v, "revision"))
		}
		return M{"conversation_id": cid, field: v[field]}
	case "context":
		return h.project()
	case "claim":
		h.revision(v)
		action := str(in, "action")
		operator := str(in, "operator_ref")
		if action == "acquire" {
			check(d.Expires <= now(), 409, "已有处理人，请稍后再试")
			if d.Lease != "" {
				h.record("timeout", nil)
			}
			d.Lease = id("lease_")
			d.Owner = h.ID
			d.Operator = operator
			v["mode"] = "human"
			h.bump("conversation.changed")
		} else {
			h.lease()
			if action == "release" {
				h.release("release")
				return M{"status": "released", "conversation_id": cid, "revision": v["revision"]}
			}
		}
		d.Expires = later(120 * time.Second)
		h.record(action, operator)
		return M{"status": map[string]string{"acquire": "acquired", "renew": "renewed"}[action], "conversation_id": cid, "revision": v["revision"], "lease_id": d.Lease, "expires_at": d.Expires}
	}
	sender := "merchant"
	if h.visitor {
		sender = "customer"
	}
	client := str(in, "client_message_id")
	check(refPattern.MatchString(client), 400, "消息标识无效")
	return h.once(sender, client, func() M {
		text := str(in, "text")
		files := []M{}
		if !h.visitor {
			h.revision(v)
			h.lease()
			check(in["seen_inbound_seq"] == v["last_inbound_seq"] && seq(str(v, "merchant_read_seq")) >= seq(str(v, "last_inbound_seq")), 409, "客户有新消息，请先阅读")
			if x := in["based_on_context_seq"]; x != nil {
				ctx := obj(v, "context")
				check(ctx["context_seq"] == x && h.fresh(ctx), 409, "业务状态已更新或过期")
			}
			d.PendingSince = ""
			d.LastReply = now()
		} else {
			check(h.app.allow(h.r, "chat-send", 120), 429, "留言过快，请稍候")
			files = h.messageFiles()
			check(nonempty(text, 4000) || text == "" && len(files) > 0, 400, "请输入 1 至 4000 字或选择附件")
			d.NeedsReview = true
			if d.PendingSince == "" {
				d.PendingSince = now()
			}
			if in["aftercare"] == true {
				d.Requested = true
			}
			if in["urgent"] == true {
				d.Urgent = true
			}
			if in["human"] == true {
				h.record("human_requested", nil)
			}
			d.Unread++
		}
		mid := id("msg_")
		n := seq(str(v, "last_seq")) + 1
		m := M{"message_id": mid, "conversation_id": cid, "sender": sender, "text": text, "seq": fmt.Sprint(n), "received_at": now(), "client_message_id": client, "files": files}
		if ref := str(in, "reply_to"); ref != "" {
			one(h.tx, "SELECT doc FROM messages WHERE id=? AND chat=?", ref, cid)
			m["reply_to"] = ref
		}
		for _, f := range files {
			execSQL(h.tx, "UPDATE attachments SET message=? WHERE id=?", mid, f["attachment_id"])
		}
		execSQL(h.tx, "INSERT INTO messages VALUES(?,?,?,?,?,?)", mid, cid, n, sender, client, encode(m))
		v["last_seq"] = m["seq"]
		v["state"] = "open"
		v["updated_at"] = now()
		if h.visitor {
			v["last_inbound_seq"] = m["seq"]
		}
		inc(v, "revision")
		h.event("message.created", mid, num(v, "revision"))
		h.record("message", mid)
		return m
	})
}
func (h *helpRequest) lease() {
	d := h.chat
	check(d.Owner == h.ID && d.Operator == h.data["operator_ref"] && d.Expires > now() && equal(d.Lease, str(h.data, "lease_id")), 409, "认领已失效，请重新认领")
}
func (h *helpRequest) once(kind, client string, fn func() M) M {
	cid := h.chat.Public["conversation_id"]
	hash := digest(encode(h.data))
	var fp string
	var b []byte
	e := h.tx.QueryRow("SELECT hash,doc FROM operations WHERE chat=? AND kind=? AND client=?", cid, kind, client).Scan(&fp, &b)
	if e == nil {
		check(fp == hash, 409, "业务编号冲突")
		return unpack(b)
	}
	if e != sql.ErrNoRows {
		must(e)
	}
	out := fn()
	execSQL(h.tx, "INSERT INTO operations VALUES(?,?,?,?,?)", cid, kind, client, hash, encode(out))
	return out
}
func (h *helpRequest) fresh(ctx M) bool {
	t, e := time.Parse(time.RFC3339, str(ctx, "as_of"))
	age := time.Since(t)
	return e == nil && age >= -time.Minute && age <= time.Duration(h.cfg.FreshSeconds)*time.Second
}

var privateText = regexp.MustCompile(`(?i)([a-z]:[\\/]|\\\\|/(home|www|etc|var|users)/|bearer\s|https?://|\.secret|提取码|密码|密钥)`)

func (h *helpRequest) fact(m M) {
	if m == nil {
		return
	}
	v := h.chat.Public
	check(!privateText.MatchString(str(m, "label")), 422, "版本说明不得携带内部信息")
	if m["package_key"] != nil {
		check(m["package_key"] == v["package_key"], 422, "分包不匹配")
	}
	if m["delivery_id"] != nil || m["version_id"] != nil || m["source"] == "delivery_center" {
		c := h.app.center
		check(c != nil, 422, "交付版本暂不可核验")
		tx, e := c.db.Begin()
		must(e)
		defer tx.Rollback()
		d := getD(tx, str(m, "delivery_id"))
		check(d.Shop == h.Shop && d.Key == v["order_key"] && d.Test == h.test && d.Package == v["package_key"], 422, "交付范围不符")
		if x := str(m, "version_id"); x != "" {
			ver := getV(tx, x)
			check(ver.Owner == d.ID && ver.Label == m["label"] && ver.Published != "", 422, "交付版本不符")
		}
	}
}
func (h *helpRequest) project() M {
	v := h.chat.Public
	in := h.data
	current := obj(v, "context")
	cid := str(v, "conversation_id")
	check(v["binding"] == "verified" && num(in, "binding_revision") == num(v, "binding_revision"), 409, "请先核实当前归属")
	receipt := M{"conversation_id": cid, "binding_revision": v["binding_revision"], "context_seq": in["context_seq"], "as_of": in["as_of"]}
	if current != nil {
		a, b := str(in, "context_seq"), str(current, "context_seq")
		if a == b && digest(encode(in)) == digest(encode(current)) {
			return receipt
		}
		check(len(a) > len(b) || len(a) == len(b) && a > b, 409, "状态序号冲突")
	}
	check((in["start_state"] == "started") == (in["first_started_at"] != nil), 422, "首次开工时间不一致")
	check(in["history"] != "unknown" || num(in, "recorded_count") == 0, 422, "历史未知不能声明次数")
	check(in["history"] != "at_least" || num(in, "recorded_count") > 0, 422, "历史下限无效")
	asof, _ := time.Parse(time.RFC3339, str(in, "as_of"))
	check(!asof.After(time.Now().Add(time.Minute)), 422, "状态时间超前")
	for _, field := range []string{"first_started_at", "last_handover_at"} {
		if x := str(in, field); x != "" {
			t, _ := time.Parse(time.RFC3339, x)
			check(!t.After(asof), 422, "事实晚于核实时间")
		}
	}
	for _, k := range []string{"customer_seen", "verified_version", "owner_version", "sent_version"} {
		f := obj(in, k)
		h.fact(f)
		if f != nil {
			t, _ := time.Parse(time.RFC3339, str(f, "at"))
			check(!t.After(asof), 422, "版本时间超前")
		}
	}
	check(!privateText.MatchString(str(in, "last_change")), 422, "禁止传入内部路径或凭据")
	if ref := str(in, "handover_ref"); ref != "" {
		key := str(v, "order_key")
		if key == "" {
			key = "legacy:" + str(v, "legacy_ref")
		}
		check(in["last_handover_at"] != nil && num(in, "recorded_count") > 0, 422, "缺少已交还记录")
		if h.deskReady {
			var conflict bool
			must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_events WHERE evidence=? AND evidence<>'' AND (shop<>? OR number<>?))", ref, h.Shop, strings.TrimPrefix(key, "分店02-")).Scan(&conflict))
			check(!conflict, 409, "交还键已绑定其他订单")
		}
		execSQL(h.tx, "INSERT OR IGNORE INTO handovers VALUES(?,?,?)", ref, h.Shop, key)
		check(string(one(h.tx, "SELECT okey FROM handovers WHERE ref=? AND shop=?", ref, h.Shop)) == key, 409, "交还键已绑定其他订单")
	}
	v["context"] = in
	h.event("context.changed", cid, num(v, "revision"))
	h.record("projection", in)
	return receipt
}
func (h *helpRequest) ticket(k string, rev int) M {
	v := h.chat.Public
	data := one(h.tx, "SELECT doc FROM tickets WHERE id=? AND chat=? AND (?=0 OR rev=?) ORDER BY rev DESC LIMIT 1", k, v["conversation_id"], rev, rev)
	return unpack(data)
}
func (h *helpRequest) evidence(ids []any, detail M, freeze bool) []M {
	messages := []M{}
	files := map[string]string{}
	v := h.chat.Public
	for _, mid := range ids {
		m := unpack(one(h.tx, "SELECT doc FROM messages WHERE chat=? AND id=?", v["conversation_id"], mid))
		messages = append(messages, m)
		for _, f := range arr(m, "files") {
			fid := str(f.(M), "attachment_id")
			files[fid] = str(m, "message_id")
			if freeze {
				h.checkFile(fid)
			}
		}
	}
	for _, field := range []string{"attachments", "submission_ids"} {
		for _, x := range arr(detail, field) {
			if field == "attachments" {
				check(files[x.(string)] != "", 422, "附件不在选中消息内")
			} else {
				check(containsID(arr(v, "submission_ids"), x.(string)), 422, "回执不属于当前会话")
			}
		}
	}
	for _, x := range arr(detail, "changes") {
		ch := x.(M)
		check(containsID(ids, str(ch, "message_id")), 422, "修改点缺少来源")
		for _, fid := range arr(ch, "attachment_ids") {
			check(files[fid.(string)] == ch["message_id"] && containsID(arr(detail, "attachments"), fid.(string)), 422, "关联附件与消息不符")
		}
		if freeze {
			check(ch["action"] != "confirm" && nonempty(str(ch, "evidence"), 1000), 422, "请核清每处改动并填写核实依据")
		}
	}
	if detail["package_key"] != nil {
		check(detail["package_key"] == v["package_key"], 422, "请核对分包")
	}
	h.fact(obj(detail, "customer_seen"))
	return messages
}
func (h *helpRequest) editTicket(op, target string) M {
	in := h.data
	v := h.chat.Public
	cid := str(v, "conversation_id")
	if op == "cases" {
		h.validate(obj(h.schemas, "CreateCase"), in)
		return h.once("case", str(in, "client_case_id"), func() M {
			h.revision(v)
			h.evidence(arr(in, "selected_message_ids"), nil, false)
			check(nonempty(str(in, "unit"), 80) && (v["unit"] == nil || v["unit"] == in["unit"]), 422, "请核对设计单元")
			k := id("case_")
			m := M{"case_id": k, "conversation_id": cid, "revision": 1, "binding_revision": v["binding_revision"], "title": in["title"], "unit": in["unit"], "state": "collecting", "selected_message_ids": in["selected_message_ids"], "updated_at": now()}
			execSQL(h.tx, "INSERT INTO tickets VALUES(?,?,?, ?,NULL)", k, 1, cid, encode(m))
			v["case_ids"] = append(arr(v, "case_ids"), k)
			h.chat.Requested = false
			h.bump("conversation.changed")
			h.event("case.changed", k, 1)
			h.record("create_case", k)
			return m
		})
	}
	h.validate(obj(h.schemas, "CaseAction"), in)
	m := h.ticket(target, 0)
	h.revision(m)
	state := str(m, "state")
	action := str(in, "action")
	allowed := map[string]string{"collecting": "update request_info submit close", "waiting_customer": "resume close", "pending_review": "resume request_info freeze close", "frozen": "close reopen", "closed": "reopen"}
	check(strings.Contains(" "+allowed[state]+" ", " "+action+" "), 409, "工单状态已变化或此操作不适用")
	if action == "request_info" || action == "close" || action == "reopen" {
		check(in["reason"] != nil, 422, "请记录原因")
	}
	inc(m, "revision")
	m["updated_at"] = now()
	var snapshot []byte
	switch action {
	case "update":
		x := obj(in, "detail")
		check(x != nil, 400, "缺少完整修改清单")
		check(x["urgency"] == "normal" || x["urgency_reason"] != nil, 422, "缺少紧急原因")
		h.evidence(arr(x, "selected_message_ids"), x, false)
		m["detail"] = x
		m["selected_message_ids"] = x["selected_message_ids"]
		m["binding_revision"] = v["binding_revision"]
	case "request_info":
		m["state"] = "waiting_customer"
	case "resume", "reopen":
		m["state"] = "collecting"
		for _, k := range []string{"close_reason", "handover_ref", "frozen_at", "snapshot_sha256", "seen_inbound_seq"} {
			delete(m, k)
		}
	case "submit":
		check(m["detail"] != nil, 422, "请先保存修改清单")
		m["state"] = "pending_review"
	case "freeze":
		check(v["binding"] == "verified" && num(v, "binding_revision") == num(m, "binding_revision") && m["unit"] == v["unit"], 409, "请重新核实归属与设计单元")
		check(in["seen_inbound_seq"] == v["last_inbound_seq"] && seq(str(v, "merchant_read_seq")) >= seq(str(v, "last_inbound_seq")), 409, "请先阅读最新留言")
		x := obj(m, "detail")
		check(len(arr(x, "changes")) > 0 && len(arr(x, "unchanged")) > 0 && len(arr(x, "conflicts")) == 0 && x["classification"] != "unknown" && !strings.Contains(str(x, "baseline"), "待核") && nonempty(str(x, "baseline"), 160), 422, "请核清底本、分类、改动、不变项和冲突")
		evidence := h.evidence(arr(m, "selected_message_ids"), x, true)
		m["state"] = "frozen"
		m["frozen_at"] = now()
		m["seen_inbound_seq"] = in["seen_inbound_seq"]
		snapshot = encode(M{"conversation": v, "case": m, "messages": evidence})
		m["snapshot_sha256"] = digest(snapshot)
		if v["last_inbound_seq"] != "0" {
			latest := unpack(one(h.tx, "SELECT doc FROM messages WHERE chat=? AND seq=?", cid, v["last_inbound_seq"]))
			h.chat.NeedsReview = !containsID(arr(m, "selected_message_ids"), str(latest, "message_id"))
		}
	case "close":
		check(in["close_reason"] != nil, 422, "请选择关闭原因")
		if in["close_reason"] == "handed_over" {
			key := str(v, "order_key")
			if key == "" {
				key = "legacy:" + str(v, "legacy_ref")
			}
			check(v["binding"] == "verified" && in["handover_ref"] != nil && num(v, "binding_revision") == num(m, "binding_revision"), 422, "缺少已核交还依据")
			var n int
			must(h.tx.QueryRow("SELECT count(*) FROM handovers WHERE ref=? AND shop=? AND okey=?", in["handover_ref"], h.Shop, key).Scan(&n))
			check(n == 1, 422, "无此订单交还记录")
			m["handover_ref"] = in["handover_ref"]
		}
		m["state"] = "closed"
		m["close_reason"] = in["close_reason"]
	}
	execSQL(h.tx, "INSERT INTO tickets VALUES(?,?,?,?,?)", target, m["revision"], cid, encode(m), snapshot)
	h.event("case.changed", target, num(m, "revision"))
	h.record(action, M{"case_id": target, "reason": in["reason"], "revision": m["revision"]})
	return m
}
