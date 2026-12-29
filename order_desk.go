package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed docs/order-desk.openapi.json
var orderDeskSpec []byte

type deskAccess struct {
	Visible, Read, Write bool
	Orders               []string
}

func defaultDeskAccess() deskAccess {
	return deskAccess{Visible: true, Orders: []string{}}
}

// JSON decodes each map value into a fresh struct. Keep the web default
// when a store only overrides its sync settings, but respect Visible:false.
func (d *deskAccess) UnmarshalJSON(data []byte) error {
	type settings deskAccess
	v := settings(defaultDeskAccess())
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*d = deskAccess(v)
	return nil
}

func (a *app) deskShops() []string {
	shops := []string{}
	if a.help != nil && a.help.deskReady {
		for _, shop := range []string{"main", "branch02"} {
			if a.OrderDesk[shop].Visible {
				shops = append(shops, shop)
			}
		}
	}
	return shops
}

const orderDeskSQL = `
CREATE TABLE IF NOT EXISTS od_events(
 seq INTEGER PRIMARY KEY AUTOINCREMENT, shop TEXT NOT NULL, number TEXT NOT NULL,
 eid TEXT NOT NULL, revision INTEGER NOT NULL, unit TEXT, version TEXT, part TEXT,
 kind TEXT, evidence TEXT, happened TEXT, recorded TEXT, actor TEXT, doc BLOB NOT NULL,
 UNIQUE(shop,eid), UNIQUE(shop,number,revision), UNIQUE(shop,number,unit,version,part,kind,evidence));
CREATE INDEX IF NOT EXISTS od_stream ON od_events(shop,seq);
CREATE INDEX IF NOT EXISTS od_time ON od_events(shop,number,happened,seq);
CREATE INDEX IF NOT EXISTS od_proof ON od_events(evidence) WHERE evidence<>'';
CREATE TABLE IF NOT EXISTS od_orders(
 shop TEXT,number TEXT,stamp TEXT DEFAULT '',follow INTEGER DEFAULT 0,active INTEGER DEFAULT 0,
 care INTEGER DEFAULT 0,verify INTEGER DEFAULT 0,closed INTEGER DEFAULT 0,unread INTEGER DEFAULT 0,
 summary BLOB,PRIMARY KEY(shop,number));
CREATE INDEX IF NOT EXISTS od_recent ON od_orders(shop,stamp DESC,number);
CREATE INDEX IF NOT EXISTS od_all ON od_orders(stamp DESC,shop,number);
CREATE TABLE IF NOT EXISTS od_links(chat TEXT PRIMARY KEY,shop TEXT,number TEXT,binding INTEGER,unit TEXT,stamp TEXT,available INTEGER);
CREATE INDEX IF NOT EXISTS od_order_links ON od_links(shop,number);
CREATE TABLE IF NOT EXISTS od_receipts(chat TEXT,sub TEXT,stamp TEXT,batch TEXT,PRIMARY KEY(chat,sub));
CREATE INDEX IF NOT EXISTS od_speaker ON history(chat,doc) WHERE op='message';
CREATE TABLE IF NOT EXISTS od_alias(shop TEXT,alias TEXT,number TEXT,chat TEXT,binding INTEGER,source TEXT,actor TEXT,stamp TEXT,
 PRIMARY KEY(shop,alias), UNIQUE(chat,binding));
CREATE TABLE IF NOT EXISTS od_dirty(chat TEXT PRIMARY KEY);
CREATE TRIGGER IF NOT EXISTS od_insert AFTER INSERT ON chats BEGIN INSERT INTO od_dirty VALUES(new.id) ON CONFLICT DO NOTHING; END;
CREATE TRIGGER IF NOT EXISTS od_update AFTER UPDATE OF doc ON chats BEGIN INSERT INTO od_dirty VALUES(new.id) ON CONFLICT DO NOTHING; END;
CREATE INDEX IF NOT EXISTS od_activity ON feed(chat,stamp DESC,seq DESC) WHERE type IN ('message.created','case.changed','submission.linked');
INSERT OR IGNORE INTO od_dirty SELECT id FROM chats WHERE NOT EXISTS (SELECT 1 FROM od_links WHERE chat=chats.id);
`

func (s *support) initOrderDesk() (err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("order desk migration failed")
		}
	}()
	for _, shop := range []string{"main", "branch02"} {
		c := s.app.OrderDesk[shop]
		if c.Visible || c.Read || c.Write {
			s.deskReady = true
		}
	}
	if !s.deskReady {
		return nil
	}
	var spec struct{ Components struct{ Schemas M } }
	must(json.Unmarshal(orderDeskSpec, &spec))
	s.deskSchema = obj(spec.Components.Schemas, "Event")
	tx, err := s.db.Begin()
	must(err)
	defer tx.Rollback()
	execSQL(tx, orderDeskSQL)
	for _, shop := range []string{"main", "branch02"} {
		c := s.app.OrderDesk[shop]
		if !c.Visible && !c.Read && !c.Write {
			continue
		}
		for _, n := range c.Orders {
			check(deskNumber(shop, n), 422, "无效订单")
			execSQL(tx, "INSERT OR IGNORE INTO od_orders(shop,number) VALUES(?,?)", shop, n)
			execSQL(tx, "INSERT OR IGNORE INTO od_dirty SELECT chat FROM od_links WHERE shop=? AND number=?", shop, n)
		}
	}
	h := &helpRequest{support: s, tx: tx}
	h.refreshDesk()
	return tx.Commit()
}

var deskNo = regexp.MustCompile(`^[A-Z0-9一-鿿][A-Z0-9一-鿿_-]{0,47}$`)
var deskCursor = regexp.MustCompile(`^[A-Za-z0-9_-]{1,240}$`)

func deskNumber(shop, n string) bool { return deskNo.MatchString(n) && orderKey(shop, n) != "" }
func (h *helpRequest) deskAllowed(shop string) bool {
	return h.admin && h.deskReady && (shop == "main" || shop == "branch02") && h.app.OrderDesk[shop].Visible
}
func deskProblem(w http.ResponseWriter, status int) {
	code := map[int]string{400: "invalid_input", 401: "unauthorized", 403: "forbidden", 404: "not_found", 409: "conflict", 410: "cursor_expired", 413: "size_limit", 415: "unsupported_type", 422: "invalid_reference", 429: "rate_limited", 500: "unavailable"}[status]
	if status == 429 || status >= 500 {
		w.Header().Set("Retry-After", "10")
	}
	send(w, status, M{"code": code, "request_id": w.Header().Get("X-Request-ID"), "retryable": status == 429 || status >= 500})
}

// Event fields are flat. Reject duplicate keys and non-integer number tokens
// before conversion to the same JSON representation used by the old validator.
func deskBody(raw []byte) M {
	check(utf8.Valid(raw), 400, "encoding")
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	start, e := d.Token()
	check(e == nil && start == json.Delim('{'), 400, "object")
	m := M{}
	for d.More() {
		k, e := d.Token()
		name, ok := k.(string)
		_, dup := m[name]
		check(e == nil && ok && !dup, 400, "field")
		v, e := d.Token()
		check(e == nil, 400, "value")
		if name == "expected_revision" {
			n, ok := v.(json.Number)
			i, err := n.Int64()
			check(ok && err == nil && i >= 0 && i < 9007199254740991, 400, "revision")
			m[name] = float64(i)
		} else {
			t, ok := v.(string)
			check(ok, 400, "string")
			m[name] = t
		}
	}
	end, e := d.Token()
	check(e == nil && end == json.Delim('}'), 400, "object")
	_, e = d.Token()
	check(e == io.EOF, 400, "end")
	return m
}
func (h *helpRequest) orderDesk() M {
	check(h.deskReady && !h.visitor && len(h.path) == 2, 404, "未开启订单会话")
	op := h.path[1]
	if h.admin {
		check(len(h.app.deskShops()) > 0, 403, "订单会话已关闭")
		h.refreshDesk()
		return h.deskWeb(op)
	}
	c := h.app.OrderDesk[h.Shop]
	switch op {
	case "events":
		check(c.Write, 404, "disabled")
		check(h.r.Method == "POST" && len(h.r.URL.RawQuery) == 0, 400, "method")
		h.require("project")
		check(h.cfg.Shops[h.Shop] == "open", 403, "closed")
		check(strings.EqualFold(strings.TrimSpace(strings.Split(h.r.Header.Get("Content-Type"), ";")[0]), "application/json"), 415, "json")
		return h.appendDesk(c)
	case "changes":
		check(c.Read, 404, "disabled")
		check(h.r.Method == "GET", 400, "method")
		h.require("read")
		return h.deskChanges()
	}
	panic(fault{404, "unknown"})
}

func (h *helpRequest) appendDesk(c deskAccess) M {
	m := deskBody(h.raw)
	h.validate(h.deskSchema, m)
	n, k, kind, id := str(m, "order_no"), str(m, "order_key"), str(m, "kind"), str(m, "event_id")
	check(h.Shop == m["shop_id"], 403, "shop")
	check(deskNumber(h.Shop, n) && orderKey(h.Shop, n) == k, 422, "order")
	check(len(h.r.Header.Values("Idempotency-Key")) == 1 && id == h.key, 400, "key")
	allowed := false
	for _, v := range c.Orders {
		if n == v {
			allowed = true
			break
		}
	}
	check(allowed, 403, "scope")
	var old []byte
	var rev int
	err := h.tx.QueryRow("SELECT doc,revision FROM od_events WHERE shop=? AND eid=?", h.Shop, id).Scan(&old, &rev)
	body := encode(m)
	if err == nil {
		check(bytes.Equal(old, body), 409, "id")
		return M{"event": m, "revision": rev}
	}
	if err != sql.ErrNoRows {
		must(err)
	}
	must(h.tx.QueryRow("SELECT coalesce(max(revision),0) FROM od_events WHERE shop=? AND number=?", h.Shop, n).Scan(&rev))
	check(rev == num(m, "expected_revision"), 409, "revision")
	stamp := str(m, "occurred_at")
	t, e := time.Parse(time.RFC3339, stamp)
	check(e == nil && t.Year() > 0 && (len(stamp) == 20 || stamp[20:22] <= "23" && stamp[23:] <= "59") && !t.After(time.Now().Add(time.Minute)), 422, "time")
	unit, version, part, proof := str(m, "unit_id"), str(m, "version_id"), str(m, "part_id"), str(m, "evidence_ref")
	for _, token := range []string{id, unit, version, part, proof, n} {
		_, credential := h.keys[token]
		check(!credential && token != h.app.pass && token != h.app.key && token != h.staffPass, 422, "credential")
	}
	if part != "" || kind == "verified" || kind == "packed" || kind == "owner_returned" || kind == "sent_confirmed" || kind == "aftercare" {
		check(version != "" && proof != "", 422, "evidence")
	}
	if proof != "" {
		check(!hexSHA.MatchString(strings.ToLower(proof)) && !strings.HasPrefix(strings.ToLower(proof), "bearer"), 422, "secret")
		var used int
		must(h.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM od_events WHERE evidence=? AND evidence<>'' AND
  (shop<>? OR number<>? OR unit<>? OR version<>? OR part<>? OR kind='aftercare' OR ?='aftercare'))
  OR EXISTS(SELECT 1 FROM handovers WHERE ref=? AND (shop<>? OR okey<>?))`, proof, h.Shop, n, unit, version, part, kind, proof, h.Shop, k).Scan(&used))
		check(used == 0, 409, "proof")
	}
	var duplicate int
	must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_events WHERE shop=? AND number=? AND unit=? AND version=? AND part=? AND kind=? AND evidence=?)", h.Shop, n, unit, version, part, kind, proof).Scan(&duplicate))
	check(duplicate == 0, 409, "duplicate")
	rev++
	execSQL(h.tx, `INSERT INTO od_events(shop,number,eid,revision,unit,version,part,kind,evidence,happened,recorded,actor,doc)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, h.Shop, n, id, rev, unit, version, part, kind, proof, t.In(zone).Format(time.RFC3339), now(), h.ID, body)
	if kind == "owner_returned" {
		execSQL(h.tx, "INSERT OR IGNORE INTO handovers VALUES(?,?,?)", proof, h.Shop, k)
	}
	h.refreshDesk()
	h.updateOrder(h.Shop, n)
	return M{"event": m, "revision": rev}
}

// Each cursor is signed for exactly one shop, read principal and environment.
// A read-key rotation invalidates the old cursor without deleting events.
func (h *helpRequest) cursorFor(seq int64) string {
	mac := hmac.New(sha256.New, []byte(h.r.Header.Get("Authorization")))
	fmt.Fprintf(mac, "order-desk/v1/%s/%s/%s/%d", h.cfg.Mode, h.Shop, h.ID, seq)
	return strconv.FormatInt(seq, 10) + "_" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (h *helpRequest) deskChanges() M {
	q, e := url.ParseQuery(h.r.URL.RawQuery)
	check(e == nil, 400, "query")
	for k, v := range q {
		check((k == "limit" || k == "cursor") && len(v) == 1 && v[0] != "", 400, "query")
	}
	size := integer(q.Get("limit"), 50, 1, 100)
	var start int64
	if cur := q.Get("cursor"); cur != "" {
		check(deskCursor.MatchString(cur), 400, "cursor")
		n, _, _ := strings.Cut(cur, "_")
		start, e = strconv.ParseInt(n, 10, 64)
		check(e == nil && start >= 0 && equal(cur, h.cursorFor(start)), 410, "cursor")
		if start != 0 {
			var exists bool
			must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_events WHERE shop=? AND seq=?)", h.Shop, start).Scan(&exists))
			check(exists, 410, "cursor")
		}
	}
	rows := rowsOf(h.tx, "SELECT seq,doc,revision FROM od_events WHERE shop=? AND seq>? ORDER BY seq LIMIT ?", h.Shop, start, size+1)
	defer rows.Close()
	list := []M{}
	more := false
	for rows.Next() {
		if len(list) == size {
			more = true
			break
		}
		var b []byte
		var rev int
		must(rows.Scan(&start, &b, &rev))
		list = append(list, M{"event": unpack(b), "revision": rev})
	}
	must(rows.Err())
	return M{"items": list, "cursor": h.cursorFor(start), "has_more": more}
}
