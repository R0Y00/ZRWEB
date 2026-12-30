package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed docs/support.openapi.json
var supportSpec []byte

type supportConfig struct {
	Mode         string
	QuotaMiB     int64
	FreshSeconds int
	Shops        map[string]string
}

func supportDefaults() supportConfig {
	return supportConfig{"live", 1024, 300, map[string]string{"main": "open", "branch02": "open"}}
}

type support struct {
	deskReady  bool
	deskSchema M
	app        *app
	db         *sql.DB
	dir        string
	test       bool
	cfg        supportConfig
	keys       map[string]principal
	staffPass  string
	schemas    M
	mu         sync.Mutex
	signal     chan struct{}
	transfer   chan struct{}
}
type principal struct{ Shop, Role, ID string }
type helpRequest struct {
	*support
	principal
	w                     http.ResponseWriter
	r                     *http.Request
	tx                    *sql.Tx
	path                  []string
	data                  M
	raw                   []byte
	key                   string
	admin, visitor, dirty bool
	chat                  *dialogue
}
type dialogue struct {
	Public                                                    M
	Device, Until, Invite, Deadline                           string
	Lease, Operator, Owner, Expires                           string
	Hint, Package, Delivery, Version, VersionLabel, Displayed string
	TypedOrder                                                bool `json:",omitempty"`
	PendingSince, LastReply                                   string
	Unread                                                    int
	NeedsReview, Requested, Urgent                            bool
}

const supportSQL = `
CREATE TABLE IF NOT EXISTS chats(id TEXT PRIMARY KEY,shop TEXT,stamp TEXT,expires TEXT,doc BLOB);
CREATE INDEX IF NOT EXISTS inbox ON chats(shop,stamp);
CREATE INDEX IF NOT EXISTS leases ON chats(expires);
CREATE TABLE IF NOT EXISTS messages(id TEXT PRIMARY KEY,chat TEXT,seq INTEGER,sender TEXT,client TEXT,doc BLOB,UNIQUE(chat,seq),UNIQUE(chat,sender,client));
CREATE TABLE IF NOT EXISTS attachments(id TEXT PRIMARY KEY,chat TEXT,device TEXT,client TEXT,name TEXT,size INTEGER,sha TEXT DEFAULT '',message TEXT DEFAULT '',stamp INTEGER,UNIQUE(chat,device,client));
CREATE INDEX IF NOT EXISTS attached ON attachments(chat,message);
CREATE TABLE IF NOT EXISTS tickets(id TEXT,rev INTEGER,chat TEXT,doc BLOB,snapshot BLOB,PRIMARY KEY(id,rev));
CREATE INDEX IF NOT EXISTS bychat ON tickets(chat,id,rev);
CREATE TABLE IF NOT EXISTS feed(seq INTEGER PRIMARY KEY AUTOINCREMENT,shop TEXT,chat TEXT,id TEXT,type TEXT,object TEXT,rev INTEGER,stamp TEXT);
CREATE INDEX IF NOT EXISTS stream ON feed(shop,seq);
CREATE INDEX IF NOT EXISTS activity ON feed(chat,seq);
CREATE TABLE IF NOT EXISTS history(seq INTEGER PRIMARY KEY,chat TEXT,actor TEXT,op TEXT,stamp TEXT,doc BLOB);
CREATE INDEX IF NOT EXISTS trail ON history(chat,seq);
CREATE TABLE IF NOT EXISTS dedup(actor TEXT,key TEXT,hash TEXT,chat TEXT,binding INTEGER,doc BLOB,stamp INTEGER,PRIMARY KEY(actor,key));
CREATE TABLE IF NOT EXISTS bootstrap(id TEXT PRIMARY KEY,actor TEXT,cursor INTEGER,expires INTEGER,doc BLOB);
CREATE TABLE IF NOT EXISTS handovers(ref TEXT PRIMARY KEY,shop TEXT,okey TEXT);
CREATE TABLE IF NOT EXISTS links(sub TEXT PRIMARY KEY,chat TEXT,doc BLOB);
CREATE TABLE IF NOT EXISTS operations(chat TEXT,kind TEXT,client TEXT,hash TEXT,doc BLOB,PRIMARY KEY(chat,kind,client));
CREATE TABLE IF NOT EXISTS downloads(shop TEXT PRIMARY KEY,n INTEGER);
CREATE INDEX IF NOT EXISTS expire_requests ON dedup(stamp);
CREATE INDEX IF NOT EXISTS expire_uploads ON attachments(message,stamp);
`

func openSupport(a *app) (*support, error) {
	cfg := a.Support
	_, lab := os.Stat(filepath.Join(a.dir, ".support-lab"))
	if (cfg.Mode == "test" && (lab != nil || a.Delivery.Mode == "live")) || (cfg.Mode == "live" && !os.IsNotExist(lab)) {
		return nil, errors.New("wrong support environment")
	}
	if (cfg.Mode != "test" && cfg.Mode != "live") || cfg.QuotaMiB < 1 || cfg.FreshSeconds < 1 {
		return nil, errors.New("invalid support settings")
	}
	s := &support{app: a, dir: filepath.Join(a.dir, "support-"+cfg.Mode), test: cfg.Mode == "test", cfg: cfg, keys: map[string]principal{}, signal: make(chan struct{}), transfer: make(chan struct{}, 2)}
	var spec struct{ Components struct{ Schemas M } }
	if err := json.Unmarshal(supportSpec, &spec); err != nil {
		return nil, err
	}
	s.schemas = spec.Components.Schemas
	for _, folder := range []string{"keys", "files", "pending"} {
		if e := os.MkdirAll(filepath.Join(s.dir, folder), 0700); e != nil {
			return nil, e
		}
	}
	path := filepath.Join(s.dir, "support.db")
	_, err := os.Stat(path)
	fresh := os.IsNotExist(err)
	for _, shop := range []string{"main", "branch02"} {
		switch cfg.Shops[shop] {
		case "open", "paused", "readonly":
		default:
			return nil, errors.New("invalid shop mode")
		}
		for _, role := range []string{"read", "reply", "operate", "project"} {
			name := filepath.Join(s.dir, "keys", shop+"-"+role+".secret")
			b, e := os.ReadFile(name)
			if os.IsNotExist(e) && fresh {
				b = []byte(id("") + id("") + "\n")
				f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err != nil {
					return nil, err
				}
				_, e = f.Write(b)
				f.Close()
			}
			k := strings.TrimSpace(string(b))
			_, duplicate := s.keys[k]
			if e != nil || !hexSHA.MatchString(k) || duplicate || k == a.pass || k == a.key {
				return nil, errors.New("invalid key")
			}
			if a.center != nil {
				for _, x := range a.center.keys {
					if equal(x, k) {
						return nil, errors.New("reused key")
					}
				}
			}
			s.keys[k] = principal{shop, role, "pc_" + digest([]byte(k))[:24]}
		}
	}
	staffFile := filepath.Join(s.dir, "keys", "staff.secret")
	if _, e := os.Stat(staffFile); os.IsNotExist(e) && fresh {
		f, e := os.OpenFile(staffFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, e
		}
		_, e = f.WriteString(id("") + id("") + "\n")
		f.Close()
		if e != nil {
			return nil, e
		}
	}
	staff, e := os.ReadFile(staffFile)
	s.staffPass = strings.TrimSpace(string(staff))
	if _, dup := s.keys[s.staffPass]; e != nil || dup || !hexSHA.MatchString(s.staffPass) || s.staffPass == a.key || s.staffPass == a.pass {
		return nil, errors.New("invalid staff password")
	}
	if a.center != nil {
		for _, x := range a.center.keys {
			if equal(x, s.staffPass) {
				return nil, errors.New("reused staff password")
			}
		}
	}
	s.db, err = sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	s.db.SetMaxOpenConns(1)
	if _, err = s.db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;" + supportSQL); err != nil {
		s.db.Close()
		return nil, err
	}
	if err := s.initOrderDesk(); err != nil {
		s.deskReady = false
		log.Print("订单会话已停用，请检查 OrderDesk 配置和数据目录")
	}
	if !s.test {
		if err := s.writePartnerConfig(); err != nil {
			log.Printf("客服配置.json 更新失败，请勿使用旧副本，请检查数据目录权限和可用空间：%v", err)
		}
	}
	return s, nil
}

// Keep the existing per-role files authoritative. Only copy validated support
// credentials and replace the private file atomically after a complete write.
func (s *support) writePartnerConfig() error {
	shops := map[string]map[string]string{"main": {}, "branch02": {}}
	for token, p := range s.keys {
		shops[p.Shop][p.Role] = token
	}
	root, err := os.OpenRoot(s.app.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return writePrivateConfig(root, "客服配置.json", M{
		"mode": s.cfg.Mode, "api_path": "/api/v1/support", "login_path": "/admin",
		"shops": shops, "staff_password": s.staffPass,
	})
}

func str(m M, k string) string { v, _ := m[k].(string); return v }
func obj(m M, k string) M      { v, _ := m[k].(M); return v }
func arr(m M, k string) []any  { v, _ := m[k].([]any); return v }
func num(m M, k string) int {
	switch v := m[k].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return 0
}
func inc(m M, k string) { m[k] = num(m, k) + 1 }
func seq(s string) int64 {
	n, e := strconv.ParseInt(s, 10, 64)
	check(e == nil && n >= 0 && strconv.FormatInt(n, 10) == s, 400, "序号无效")
	return n
}
func integer(s string, fallback, lo, hi int) int {
	if s == "" {
		return fallback
	}
	n, e := strconv.Atoi(s)
	check(e == nil && n >= lo && n <= hi, 400, "参数超出范围")
	return n
}
func later(d time.Duration) string { return time.Now().In(zone).Add(d).Format(time.RFC3339) }
func unpack(b []byte) M            { var m M; must(json.Unmarshal(b, &m)); return m }
func nonempty(t string, n int) bool {
	return strings.TrimSpace(t) != "" && utf8.RuneCountInString(t) <= n
}
func containsID(ids []any, key string) bool {
	for _, x := range ids {
		if x == key {
			return true
		}
	}
	return false
}

var refPattern = regexp.MustCompile("^[A-Za-z0-9_-]{8,96}$")

// Apply the structural constraints from the bundled v1 schema. Conditional
// business constraints are checked by the operation that owns the state.
func (s *support) validate(rule M, value any) {
	if ref := str(rule, "$ref"); ref != "" {
		rule = obj(s.schemas, strings.TrimPrefix(ref, "#/components/schemas/"))
	}
	ok := true
	switch str(rule, "type") {
	case "object":
		m, yes := value.(M)
		ok = yes && m != nil
		for _, x := range arr(rule, "required") {
			if _, found := m[x.(string)]; !found {
				ok = false
			}
		}
		for k, v := range m {
			sub := obj(obj(rule, "properties"), k)
			check(sub != nil, 400, "含未允许的字段")
			s.validate(sub, v)
		}
	case "string":
		t, yes := value.(string)
		n := utf8.RuneCountInString(t)
		ok = yes && n >= num(rule, "minLength") && (num(rule, "maxLength") == 0 || n <= num(rule, "maxLength")) && !strings.ContainsRune(t, 0)
		if p := str(rule, "pattern"); p != "" {
			ok = ok && regexp.MustCompile(p).MatchString(t)
		}
		if rule["format"] == "date-time" {
			_, e := time.Parse(time.RFC3339, t)
			ok = ok && e == nil
		}
	case "integer":
		n, yes := value.(float64)
		ok = yes && n == float64(int(n)) && int(n) >= num(rule, "minimum") && (num(rule, "maximum") == 0 || int(n) <= num(rule, "maximum"))
	case "array":
		a, yes := value.([]any)
		ok = yes && len(a) >= num(rule, "minItems") && (num(rule, "maxItems") == 0 || len(a) <= num(rule, "maxItems"))
		seen := map[string]bool{}
		for _, v := range a {
			s.validate(obj(rule, "items"), v)
			if rule["uniqueItems"] == true {
				k := string(encode(v))
				if seen[k] {
					ok = false
				}
				seen[k] = true
			}
		}
	default:
		ok = false
	}
	if choices := arr(rule, "enum"); len(choices) > 0 {
		found := false
		for _, v := range choices {
			if v == value {
				found = true
			}
		}
		ok = ok && found
	}
	check(ok, 400, "字段不符合客服接口约定")
}
func (s *support) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.signal)
	s.signal = make(chan struct{})
}
func (h *helpRequest) deny(n int, msg string) {
	if strings.HasPrefix(h.r.URL.Path, "/api/v1/support/order-desk/") {
		deskProblem(h.w, n)
		return
	}
	code := map[int]string{400: "invalid_input", 401: "unauthorized", 403: "forbidden", 404: "not_found", 409: "conflict", 410: "expired", 413: "size_limit", 415: "unsupported_type", 416: "range_invalid", 422: "invalid_reference", 429: "rate_limited", 500: "unavailable", 507: "storage_full"}[n]
	if n == 429 {
		h.w.Header().Set("Retry-After", "10")
	}
	send(h.w, n, M{"request_id": h.w.Header().Get("X-Request-ID"), "error": M{"code": code, "message": msg, "retryable": n == 429 || n == 500 || n == 507}})
}
func (s *support) handle(w http.ResponseWriter, r *http.Request, session string) {
	h := &helpRequest{support: s, w: w, r: r, admin: session != ""}
	defer func() {
		if x := recover(); x != nil {
			if f, ok := x.(fault); ok {
				h.deny(f.status, f.msg)
			} else {
				log.Print("support unavailable ", w.Header().Get("X-Request-ID"))
				h.deny(500, "客服暂不可用，请稍后再试")
			}
		}
	}()
	check(requestOrigin(r) != "", 400, "站点地址无效")
	check(s.app.allow(r, "support", 480), 429, "操作过于频繁")
	path := r.URL.Path
	switch {
	case h.admin:
		h.principal = principal{"", "admin", "web_" + session}
		path = strings.TrimPrefix(path, "/manage/support/")
	case strings.HasPrefix(path, "/help"):
		h.visitor = true
		h.Role = "visitor"
		if path == "/help" && r.Method == "GET" {
			http.ServeFileFS(w, r, pages, "web/help.html")
			return
		}
		path = strings.TrimPrefix(path, "/help/")
	default:
		for k, p := range s.keys {
			if equal(r.Header.Get("Authorization"), "Bearer "+k) {
				h.principal = p
				break
			}
		}
		check(h.ID != "", 401, "客服凭据无效")
		path = strings.TrimPrefix(path, "/api/v1/support/")
	}
	h.path = strings.Split(path, "/")
	if !h.admin && !h.visitor && h.path[0] == "order-desk" {
		check(len(r.Header.Values("Authorization")) == 1, 401, "身份无效")
		check(s.deskReady, 404, "未开启")
	}
	if r.Method != "GET" {
		if h.admin || h.visitor {
			check(r.Header.Get("Origin") == requestOrigin(r) && r.Header.Get("X-Inbox") == "1", 403, "来源无效")
		}
		h.key = r.Header.Get("Idempotency-Key")
		check(refPattern.MatchString(h.key), 400, "请提供幂等键")
		limit := int64(128 * 1024)
		if h.visitor && len(h.path) == 3 && h.path[1] == "part" {
			select {
			case s.transfer <- struct{}{}:
				defer func() { <-s.transfer }()
			default:
				panic(fault{429, "上传繁忙"})
			}
			limit = chunk
		}
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		check(e == nil, 413, "请求过大或中断")
		h.raw = b
		if limit != chunk {
			parse(b, &h.data)
			check(h.data != nil, 400, "需要 JSON 对象")
		}
	}
	wait := integer(r.URL.Query().Get("wait"), 0, 0, 25)
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		s.mu.Lock()
		signal := s.signal
		s.mu.Unlock()
		out := h.run()
		if h.dirty {
			s.notify()
		}
		if out == nil {
			return
		}
		if wait == 0 || out["idle"] != true || time.Now().After(deadline) {
			delete(out, "idle")
			ok(w, out)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Until(deadline)):
			wait = 0
		case <-signal:
		}
	}
}
func (h *helpRequest) run() M {
	tx, e := h.db.BeginTx(h.r.Context(), nil)
	must(e)
	defer tx.Rollback()
	h.tx = tx
	h.chat = nil
	h.dirty = false
	p := h.path
	get := h.r.Method == "GET"
	q := h.r.URL.Query()
	if !h.visitor && p[0] == "order-desk" {
		out := h.orderDesk()
		must(tx.Commit())
		return out
	}
	if h.visitor && len(p) == 1 && !get && h.r.Method == "POST" && (p[0] == "start" || p[0] == "redeem") {
		out := h.enter(p[0])
		must(tx.Commit())
		return out
	}
	if get && len(p) == 1 && !h.visitor {
		h.require("read")
		var out M
		switch p[0] {
		case "events":
			out = h.events()
		case "bootstrap":
			out = h.bootstrap()
		case "desk":
			check(h.admin, 403, "仅限后台")
			out = h.desk()
		default:
			panic(fault{404, "接口不存在"})
		}
		must(tx.Commit())
		return out
	}
	check(len(p) >= 2 && len(p) <= 3, 404, "接口不存在")
	var cid, op, target string
	if h.visitor {
		cid = p[0]
		op = p[1]
		check((len(p) == 3) == (op == "content" || op == "part" || op == "finish" || op == "cancel"), 404, "接口不存在")
		if len(p) == 3 {
			target = p[2]
		}
	} else {
		target = p[1]
		op = "detail"
		if len(p) == 3 {
			op = p[2]
		}
		switch p[0] {
		case "conversations":
			check(len(p) == 2 || op != "detail" && op != "content" && op != "actions" && op != "case", 404, "接口不存在")
			cid = target
		case "cases":
			check(len(p) == 2 && get || op == "actions" && !get, 404, "接口不存在")
			cid = string(one(tx, "SELECT chat FROM tickets WHERE id=? LIMIT 1", target))
			if op == "detail" {
				op = "case"
			}
		case "files":
			check(op == "content", 404, "接口不存在")
			cid = string(one(tx, "SELECT chat FROM attachments WHERE id=?", target))
		default:
			panic(fault{404, "接口不存在"})
		}
	}
	h.load(cid)
	d := h.chat
	v := d.Public
	if h.admin && q.Get("desk") == "1" {
		check(h.deskAllowed(h.Shop) && q.Get("shop") == h.Shop && v["binding"] == "verified" && q.Get("binding") == fmt.Sprint(v["binding_revision"]), 409, "订单归属已变化")
		check(h.linkNumber(v) == q.Get("number") && q.Get("number") != "", 409, "订单归属已变化")
	}
	if h.visitor {
		c, e := h.r.Cookie("zr_chat")
		check(e == nil && equal(d.Device, digest([]byte(c.Value))) && d.Until > now() && v["binding"] != "frozen", 410, "访问已失效，请联系商家重新核实")
		h.ID = "guest_" + d.Device
	}
	if !h.admin && !h.visitor && v["binding"] == "frozen" {
		check(get && op == "detail", 403, "会话已撤权")
	}
	if get {
		if h.visitor {
			check(op == "thread" || op == "content", 403, "仅限本次对话")
		}
		h.require("read")
		var out M
		switch op {
		case "content":
			h.download(target)
			return nil
		case "thread":
			check(h.admin || h.visitor, 403, "仅限网页")
			out = h.thread()
		case "detail":
			out = visibleChat(v)
		case "messages":
			out = h.messages()
		case "case":
			out = h.ticket(target, integer(q.Get("revision"), 0, 0, 2147483647))
		case "snapshot":
			check(h.admin, 403, "仅限后台")
			raw := one(tx, "SELECT snapshot FROM tickets WHERE chat=? AND id=? AND rev=? AND snapshot IS NOT NULL", cid, q.Get("case"), q.Get("revision"))
			if q.Get("raw") == "1" {
				h.record("snapshot_export", q.Get("case"))
				must(tx.Commit())
				h.w.Header().Set("Content-Type", "application/json")
				h.w.Header().Set("Content-Disposition", "attachment; filename=snapshot.json")
				h.w.Write(raw)
				return nil
			}
			out = unpack(raw)
		default:
			panic(fault{404, "接口不存在"})
		}
		must(tx.Commit())
		return out
	}
	check(h.cfg.Shops[h.Shop] != "readonly" || h.visitor && op == "logout" || h.admin && op == "freeze", 403, "店铺客服暂时只读")
	check(h.r.Method == "POST" && op != "context" || h.r.Method == "PUT" && op == "context", 400, "方法错误")
	if h.visitor {
		switch op {
		case "messages", "read", "attach", "part", "finish", "cancel", "supplement", "logout":
		default:
			panic(fault{403, "操作无权"})
		}
	}
	check(op != "detail" && op != "thread" && op != "snapshot" && op != "content", 404, "接口不存在")
	roles := map[string]string{"read": "read", "claim": "reply", "messages": "reply", "cases": "operate", "actions": "operate", "context": "project"}
	if !h.visitor {
		check(!(h.admin && op == "context"), 403, "仅允许电脑同步状态")
		role := roles[op]
		if role == "" {
			check(h.admin, 403, "仅限网页")
		} else {
			h.require(role)
		}
	}
	if v["binding"] == "frozen" {
		check(h.admin && (op == "restore" || op == "note"), 403, "会话已冻结")
	}
	hash := digest(encode([]string{h.r.Method, h.r.URL.RequestURI(), digest(h.raw)}))
	var saved []byte
	var fp string
	var rev int
	e = tx.QueryRow("SELECT hash,binding,doc FROM dedup WHERE actor=? AND key=?", h.ID, h.key).Scan(&fp, &rev, &saved)
	if e == nil {
		check(fp == hash && rev == num(v, "binding_revision"), 409, "幂等键冲突或归属已变")
		return unpack(saved)
	}
	if e != sql.ErrNoRows {
		must(e)
	}
	var out M
	switch op {
	case "messages", "read", "claim", "context":
		out = h.activity(op)
	case "cases", "actions":
		out = h.editTicket(op, target)
	case "attach", "part", "finish", "cancel":
		check(h.visitor, 403, "仅限访客")
		out = h.upload(op, target)
	case "supplement":
		check(h.visitor, 403, "仅限访客")
		out = h.supplement()
	default:
		out = h.control(op)
	}
	h.save()
	execSQL(tx, "INSERT INTO dedup VALUES(?,?,?,?,?,?,?)", h.ID, h.key, hash, cid, num(v, "binding_revision"), encode(out), time.Now().Unix())
	must(tx.Commit())
	return out
}
func (h *helpRequest) require(role string) {
	check(h.admin || h.visitor || h.Role == role, 403, "客服操作权限不足")
}
func (h *helpRequest) load(cid string) {
	var d dialogue
	must(json.Unmarshal(one(h.tx, "SELECT doc FROM chats WHERE id=?", cid), &d))
	shop := str(d.Public, "shop_id")
	check(h.admin || h.visitor || h.Shop == shop, 404, "会话不存在")
	h.chat = &d
	h.Shop = shop
}
func (h *helpRequest) save() {
	v := h.chat.Public
	execSQL(h.tx, "INSERT INTO chats VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET doc=excluded.doc,stamp=excluded.stamp,expires=excluded.expires", v["conversation_id"], h.Shop, v["updated_at"], h.chat.Expires, encode(h.chat))
}
func (h *helpRequest) event(kind, resource string, rev int) {
	v := h.chat.Public
	execSQL(h.tx, "INSERT INTO feed(shop,chat,id,type,object,rev,stamp) VALUES(?,?,?,?,?,?,?)", h.Shop, v["conversation_id"], id("evt_"), kind, resource, rev, now())
	h.dirty = true
}
func (h *helpRequest) record(op string, detail any) {
	execSQL(h.tx, "INSERT INTO history(chat,actor,op,stamp,doc) VALUES(?,?,?,?,?)", h.chat.Public["conversation_id"], h.ID, op, now(), encode(detail))
}
func (h *helpRequest) bump(kind string) {
	v := h.chat.Public
	inc(v, "revision")
	v["updated_at"] = now()
	h.event(kind, str(v, "conversation_id"), num(v, "revision"))
}
func (h *helpRequest) events() M {
	q := h.r.URL.Query()
	limit := integer(q.Get("limit"), 50, 1, 100)
	cur := q.Get("cursor")
	if cur == "" {
		cur = "0"
	}
	start := seq(cur)
	rows := rowsOf(h.tx, "SELECT seq,id,chat,type,object,rev,stamp FROM feed WHERE shop=? AND seq>? ORDER BY seq LIMIT ?", h.Shop, start, limit+1)
	defer rows.Close()
	items := []M{}
	more := false
	for rows.Next() {
		if len(items) == limit {
			more = true
			break
		}
		var n int64
		var eid, cid, k, res, t string
		var rev int
		must(rows.Scan(&n, &eid, &cid, &k, &res, &rev, &t))
		cur = fmt.Sprint(n)
		items = append(items, M{"seq": cur, "shop_id": h.Shop, "test": h.test, "conversation_id": cid, "event_id": eid, "type": k, "resource_id": res, "revision": rev, "occurred_at": t})
	}
	must(rows.Err())
	return M{"items": items, "has_more": more, "next_cursor": cur, "idle": len(items) == 0}
}
func visibleChat(v M) M {
	if v["binding"] == "frozen" {
		delete(v, "submission_ids")
		v["case_ids"] = []any{}
	}
	return v
}
func (h *helpRequest) bootstrap() M {
	q := h.r.URL.Query()
	limit := integer(q.Get("limit"), 50, 1, 100)
	snap := q.Get("snapshot_id")
	page := q.Get("page")
	var docs []M
	var cursor int64
	offset := 0
	if snap == "" {
		check(page == "", 400, "需要快照标识")
		snap = id("snap_")
		must(h.tx.QueryRow("SELECT coalesce(max(seq),0) FROM feed WHERE shop=?", h.Shop).Scan(&cursor))
		rows := rowsOf(h.tx, "SELECT doc FROM chats WHERE shop=? ORDER BY id", h.Shop)
		defer rows.Close()
		docs = []M{}
		for rows.Next() {
			var b []byte
			var d dialogue
			must(rows.Scan(&b))
			must(json.Unmarshal(b, &d))
			docs = append(docs, visibleChat(d.Public))
		}
		must(rows.Err())
		rows.Close()
		if len(docs) > limit {
			execSQL(h.tx, "INSERT INTO bootstrap VALUES(?,?,?,?,?)", snap, h.ID, cursor, time.Now().Unix()+900, encode(docs))
		}
	} else {
		var b []byte
		check(h.tx.QueryRow("SELECT cursor,doc FROM bootstrap WHERE id=? AND actor=? AND expires>?", snap, h.ID, time.Now().Unix()).Scan(&cursor, &b) == nil, 410, "快照过期，请重新建立")
		must(json.Unmarshal(b, &docs))
		offset = integer(page, -1, 0, len(docs))
		check(offset >= 0, 400, "需要页码")
	}
	end := min(len(docs), offset+limit)
	next := ""
	if end < len(docs) {
		next = fmt.Sprint(end)
	}
	return M{"snapshot_id": snap, "at_cursor": fmt.Sprint(cursor), "next_page": next, "conversations": docs[offset:end]}
}
func (s *support) maintain(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.sweep()
		}
	}
}
func (s *support) sweep() {
	defer func() {
		if recover() != nil {
			log.Print("support housekeeping deferred")
		}
	}()
	tx, e := s.db.Begin()
	must(e)
	defer tx.Rollback()
	h := &helpRequest{support: s, tx: tx, admin: true, principal: principal{ID: "server"}}
	rows := rowsOf(tx, "SELECT id FROM chats WHERE expires<>'' AND expires<=?", now())
	var ids []string
	for rows.Next() {
		var cid string
		must(rows.Scan(&cid))
		ids = append(ids, cid)
	}
	rows.Close()
	for _, cid := range ids {
		h.load(cid)
		h.release("timeout")
		h.save()
	}
	execSQL(tx, "DELETE FROM bootstrap WHERE expires<=?", time.Now().Unix())
	execSQL(tx, "DELETE FROM dedup WHERE stamp<?", time.Now().Unix()-604800)
	h.cleanFiles()
	h.reconcile()
	must(tx.Commit())
	if h.dirty {
		s.notify()
	}
}
