package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	qr "github.com/skip2/go-qrcode"
)

type deliveryConfig struct {
	Mode                        string
	Days, Parallel              int
	FileMiB, QuotaMiB, DailyMiB int64
}

func deliveryDefaults() deliveryConfig { return deliveryConfig{"off", 7, 2, 300, 2048, 4096} }

type scope struct{ store, kind, role string }
type center struct {
	*app
	db        *sql.DB
	dir       string
	box       cipher.AEAD
	macKey    []byte
	keys      map[scope]string
	transfers chan struct{}
}

const deliverySQL = `
CREATE TABLE IF NOT EXISTS deliveries(id TEXT PRIMARY KEY,store TEXT,okey TEXT,package TEXT,kind TEXT,test INTEGER,token TEXT UNIQUE,doc BLOB,UNIQUE(store,okey,package,kind,test));
CREATE TABLE IF NOT EXISTS versions(id TEXT PRIMARY KEY,owner TEXT,doc BLOB);
CREATE INDEX IF NOT EXISTS version_owner ON versions(owner);
CREATE TABLE IF NOT EXISTS audit(seq INTEGER PRIMARY KEY AUTOINCREMENT,owner TEXT,version TEXT,stamp TEXT,event TEXT,actor TEXT,n INTEGER DEFAULT 0);
CREATE INDEX IF NOT EXISTS audit_owner ON audit(owner,seq);
CREATE TABLE IF NOT EXISTS retries(actor TEXT,key TEXT,hash TEXT,answer BLOB,PRIMARY KEY(actor,key));
CREATE TABLE IF NOT EXISTS traffic(day TEXT PRIMARY KEY,bytes INTEGER);
CREATE TABLE IF NOT EXISTS approvals(key TEXT PRIMARY KEY,version TEXT);
`

func newCenter(a *app) (*center, error) {
	cfg := a.Delivery
	if (cfg.Mode != "test" && cfg.Mode != "live") || cfg.Days < 1 || cfg.Days > 365 || cfg.Parallel < 1 || cfg.Parallel > 32 || cfg.FileMiB < 1 || cfg.QuotaMiB < cfg.FileMiB || cfg.DailyMiB < 1 {
		return nil, errors.New("invalid Delivery config")
	}
	c := &center{app: a, dir: filepath.Join(a.dir, "delivery"), keys: map[scope]string{}, transfers: make(chan struct{}, cfg.Parallel)}
	for _, folder := range []string{"keys", "staging", "objects"} {
		if e := os.MkdirAll(filepath.Join(c.dir, folder), 0700); e != nil {
			return nil, e
		}
	}
	path := filepath.Join(c.dir, "delivery.db")
	_, err := os.Stat(path)
	fresh := os.IsNotExist(err)
	if err != nil && !fresh {
		return nil, err
	}
	secret := func(name string) (string, error) {
		file := filepath.Join(c.dir, "keys", name+".secret")
		data, e := os.ReadFile(file)
		if fresh && os.IsNotExist(e) {
			data = []byte(id("") + id("") + "\n")
			f, x := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if x != nil {
				return "", x
			}
			_, e = f.Write(data)
			if e == nil {
				e = f.Sync()
			}
			f.Close()
		}
		s := strings.TrimSpace(string(data))
		if e != nil || len(s) != 64 {
			return "", errors.New("missing or invalid delivery key: " + name)
		}
		return s, nil
	}
	master, e := secret("server")
	if e != nil {
		return nil, e
	}
	key, e := hex.DecodeString(master)
	if e != nil {
		return nil, errors.New("invalid server key")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	c.box, e = cipher.NewGCMWithRandomNonce(block)
	if e != nil {
		return nil, e
	}
	c.macKey = []byte(digest(append(key, []byte("pickup")...)))
	for _, shop := range []string{"main", "branch02"} {
		for _, kind := range []string{"final", "preview"} {
			for _, role := range []string{"test", "upload", "publish"} {
				k, e := secret(shop + "-" + kind + "-" + role)
				if e != nil {
					return nil, e
				}
				if k == master || k == a.pass || k == a.key {
					return nil, errors.New("reused delivery key")
				}
				for _, old := range c.keys {
					if equal(old, k) {
						return nil, errors.New("duplicate delivery key")
					}
				}
				c.keys[scope{shop, kind, role}] = k
			}
		}
	}
	c.db, e = sql.Open("sqlite", path)
	if e != nil {
		return nil, e
	}
	c.db.SetMaxOpenConns(1)
	if _, e = c.db.Exec("PRAGMA journal_mode=WAL;PRAGMA synchronous=FULL;" + deliverySQL); e != nil {
		c.db.Close()
		return nil, e
	}
	return c, nil
}
func (c *center) seal(data []byte, label string) []byte {
	return c.box.Seal(nil, nil, data, []byte(label))
}
func (c *center) unseal(data []byte, label string) []byte {
	v, e := c.box.Open(nil, nil, data, []byte(label))
	must(e)
	return v
}
func (c *center) mac(msg string) string {
	h := hmac.New(sha256.New, c.macKey)
	h.Write([]byte(msg))
	return hex.EncodeToString(h.Sum(nil))
}

type delivery struct {
	CodeCheck                                                              string
	ID, Shop, Number, Key, Package, Kind, Token, Current, Expires, Changed string
	Code                                                                   []byte
	Rev                                                                    int
	Test, Revoked                                                          bool
}
type version struct {
	ID, Owner, Label, Name, Hash, Created, Ready, Published, Until, State string
	Size, Offset                                                          int64
}

func (d delivery) state() string {
	if d.Revoked {
		return "revoked"
	}
	if d.Current == "" {
		return "draft"
	}
	if d.Expires <= now() {
		return "expired"
	}
	return "active"
}
func (v version) view() M {
	return M{"version_id": v.ID, "upload_id": v.ID, "version": v.Label, "filename": v.Name, "size_bytes": v.Size, "sha256": v.Hash, "state": v.State, "offset": v.Offset, "chunk_size": chunk, "upload_expires_at": v.Until, "created_at": v.Created, "ready_at": v.Ready, "published_at": v.Published}
}

type fault struct {
	status int
	msg    string
}

func check(ok bool, n int, msg string) {
	if !ok {
		panic(fault{n, msg})
	}
}
func must(e error) {
	if e != nil {
		panic(e)
	}
}
func encode(v any) []byte { b, e := json.Marshal(v); must(e); return b }
func parse(data []byte, v any) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	check(d.Decode(v) == nil && d.Decode(new(any)) == io.EOF, 400, "请求字段有误")
}
func execSQL(tx *sql.Tx, q string, args ...any) { _, e := tx.Exec(q, args...); must(e) }
func rowsOf(tx *sql.Tx, q string, args ...any) *sql.Rows {
	rows, e := tx.Query(q, args...)
	must(e)
	return rows
}
func one(tx *sql.Tx, q string, args ...any) []byte {
	var b []byte
	e := tx.QueryRow(q, args...).Scan(&b)
	check(e != sql.ErrNoRows, 404, "记录不存在")
	must(e)
	return b
}
func getD(tx *sql.Tx, k string) delivery {
	var d delivery
	must(json.Unmarshal(one(tx, "SELECT doc FROM deliveries WHERE id=?", k), &d))
	return d
}
func getV(tx *sql.Tx, k string) version {
	var v version
	if k != "" {
		must(json.Unmarshal(one(tx, "SELECT doc FROM versions WHERE id=?", k), &v))
	}
	return v
}
func saveD(tx *sql.Tx, d delivery) {
	execSQL(tx, "UPDATE deliveries SET doc=?,token=? WHERE id=?", encode(d), d.Token, d.ID)
}
func saveV(tx *sql.Tx, v version) {
	execSQL(tx, "INSERT INTO versions VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET doc=excluded.doc", v.ID, v.Owner, encode(v))
}
func audit(tx *sql.Tx, d delivery, vid, event, actor string, n int64) {
	execSQL(tx, "INSERT INTO audit(owner,version,stamp,event,actor,n) VALUES(?,?,?,?,?,?)", d.ID, vid, now(), event, actor, n)
}
func versions(tx *sql.Tx, k string) []version {
	rows := rowsOf(tx, "SELECT doc FROM versions WHERE owner=? ORDER BY rowid DESC", k)
	defer rows.Close()
	list := []version{}
	for rows.Next() {
		var b []byte
		var v version
		must(rows.Scan(&b))
		must(json.Unmarshal(b, &v))
		list = append(list, v)
	}
	must(rows.Err())
	return list
}
func view(tx *sql.Tx, d delivery) M {
	v := getV(tx, d.Current)
	var times, started int
	var last string
	must(tx.QueryRow("SELECT count(CASE WHEN event='complete' THEN 1 END),count(CASE WHEN event='start' THEN 1 END),coalesce(max(CASE WHEN event='start' THEN stamp END),'') FROM audit WHERE owner=? AND version=?", d.ID, d.Current).Scan(&times, &started, &last))
	return M{"delivery_id": d.ID, "shop_id": d.Shop, "order_no": d.Number, "order_key": d.Key, "kind": d.Kind, "package_key": d.Package, "test": d.Test, "revision": d.Rev, "state": d.state(), "version_id": d.Current, "version": v.Label, "size_bytes": v.Size, "filename": v.Name, "published_at": d.Changed, "expires_at": d.Expires, "downloads": times, "requests": started, "last_request": last}
}
func (c *center) resetCode(d *delivery) {
	// Eight random hexadecimal characters, encrypted with delivery-specific AAD.
	code := strings.ToUpper(id("")[:8])
	d.CodeCheck = c.mac("code/" + d.ID + "/" + code)
	d.Code = c.seal([]byte(code), d.ID)
}
func (c *center) route(w http.ResponseWriter, r *http.Request, admin bool) {
	defer func() {
		if x := recover(); x != nil {
			if f, ok := x.(fault); ok {
				fail(w, f.status, f.msg)
			} else {
				log.Print("delivery error ", w.Header().Get("X-Request-ID"))
				internal(w)
			}
		}
	}()
	if strings.HasPrefix(r.URL.Path, "/d/") {
		c.pickup(w, r)
		return
	}
	s := scope{role: "admin"}
	path := strings.TrimPrefix(r.URL.Path, "/manage/")
	if !admin {
		path = strings.TrimPrefix(r.URL.Path, "/api/v1/")
		found := false
		for k, secret := range c.keys {
			if equal(r.Header.Get("Authorization"), "Bearer "+secret) {
				s = k
				found = true
				break
			}
		}
		check(found, 401, "需要交付专用凭据")
		check(c.Delivery.Mode == "live" || s.role == "test", 403, "当前仅允许测试订单")
	}
	parts := strings.Split(path, "/")
	check(len(parts) > 0 && (parts[0] == "deliveries" || (!admin && parts[0] == "uploads" && len(parts) > 1)), 404, "接口不存在")
	if r.Method == "GET" {
		tx, e := c.db.Begin()
		must(e)
		defer tx.Rollback()
		data := c.query(tx, r, parts, s)
		must(tx.Commit())
		if png, yes := data.([]byte); yes {
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		} else {
			ok(w, data)
		}
		return
	}
	if !c.slot(w) {
		return
	}
	defer c.release()
	key := r.Header.Get("Idempotency-Key")
	check(len(key) >= 12 && len(key) <= 128, 400, "缺少有效幂等键")
	limit := int64(16384)
	if r.Method == "PUT" {
		limit = chunk
	}
	body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	check(e == nil, 413, "请求过大或中断")
	actor := s.store + "/" + s.kind + "/" + s.role
	fingerprint := digest(encode([]string{r.Method, path, digest(body), r.Header.Get("Content-Range"), r.Header.Get("X-Part-SHA256"), requestOrigin(r)}))
	result := func() []byte {
		tx, e := c.db.Begin()
		must(e)
		defer tx.Rollback()
		var fp string
		var answer []byte
		e = tx.QueryRow("SELECT hash,answer FROM retries WHERE actor=? AND key=?", actor, key).Scan(&fp, &answer)
		aad := actor + "/" + key
		if e == nil {
			check(fp == fingerprint, 409, "幂等键已用于其他请求")
			return c.unseal(answer, aad)
		}
		if e != sql.ErrNoRows {
			must(e)
		}
		out := c.change(tx, r, parts, s, body)
		answer = encode(out)
		execSQL(tx, "INSERT INTO retries VALUES(?,?,?,?)", actor, key, fingerprint, c.seal(answer, aad))
		must(tx.Commit())
		return answer
	}()
	w.Header().Set("Content-Type", "application/json")
	w.Write(result)
}
func (s scope) allows(d delivery) bool {
	return s.role == "admin" || s.store == d.Shop && s.kind == d.Kind && d.Test == (s.role == "test")
}
func (c *center) access(s scope, d delivery) {
	check(s.allows(d) && (c.Delivery.Mode == "live" || d.Test), 403, "无此交付权限")
}
func (c *center) query(tx *sql.Tx, r *http.Request, p []string, s scope) any {
	q := r.URL.Query()
	if len(p) == 1 {
		cur, err := strconv.ParseInt(q.Get("cursor"), 10, 64)
		check(q.Get("cursor") == "" || err == nil && cur >= 0, 400, "游标无效")
		rows := rowsOf(tx, `SELECT d.doc,max(a.seq) last FROM deliveries d JOIN audit a ON d.id=a.owner WHERE a.seq>? GROUP BY d.id ORDER BY last`, cur)
		var matches []delivery
		var seqs []int64
		for rows.Next() {
			var b []byte
			var n int64
			must(rows.Scan(&b, &n))
			var d delivery
			must(json.Unmarshal(b, &d))
			if !s.allows(d) || c.Delivery.Mode != "live" && !d.Test {
				continue
			}
			if x := q.Get("shop_id"); x != "" && x != d.Shop {
				continue
			}
			if x := q.Get("order_key"); x != "" && x != d.Key && orderKey(d.Shop, x) != d.Key {
				continue
			}
			if x := q.Get("order_no"); x != "" && orderKey(d.Shop, x) != d.Key {
				continue
			}
			if x := q.Get("state"); x != "" && x != d.state() {
				continue
			}
			if x := q.Get("date"); x != "" && !strings.HasPrefix(d.Changed, x) {
				continue
			}
			if x := q.Get("test"); x != "" && x != strconv.FormatBool(d.Test) {
				continue
			}
			matches = append(matches, d)
			seqs = append(seqs, n)
		}
		must(rows.Err())
		rows.Close()
		items := []M{}
		counts := map[string]int{"main": 0, "branch02": 0}
		more := false
		for i, d := range matches {
			m := view(tx, d)
			if x := q.Get("version"); x != "" && x != m["version"] {
				continue
			}
			if x := q.Get("downloaded"); x != "" && x != strconv.FormatBool(m["requests"].(int) > 0) {
				continue
			}
			if !d.Test {
				counts[d.Shop]++
			}
			if s.role != "admin" && len(items) == 100 {
				more = true
				break
			}
			cur = seqs[i]
			items = append(items, m)
		}
		out := M{"items": items, "has_more": more, "next_cursor": strconv.FormatInt(cur, 10)}
		if s.role == "admin" {
			out["stats"] = counts
			out["storage"] = c.usage(tx)
			out["mode"] = c.Delivery.Mode
		}
		return out
	}
	if p[0] == "uploads" && len(p) == 2 {
		v := getV(tx, p[1])
		c.access(s, getD(tx, v.Owner))
		return v.view()
	}
	check(p[0] == "deliveries" && len(p) <= 3, 404, "接口不存在")
	d := getD(tx, p[1])
	c.access(s, d)
	if len(p) == 3 && p[2] == "qr" && s.role == "admin" {
		check(d.state() == "active", 410, "链接不可用")
		b, e := qr.Encode(requestOrigin(r)+"/d/"+d.Token, qr.Medium, 512)
		must(e)
		audit(tx, d, d.Current, "qr", "admin", 0)
		return b
	}
	m := view(tx, d)
	vs := []M{}
	for _, v := range versions(tx, d.ID) {
		vs = append(vs, v.view())
	}
	m["versions"] = vs
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	rows := rowsOf(tx, "SELECT seq,stamp,version,event,actor,n FROM audit WHERE owner=? AND (?=0 OR seq<?) ORDER BY seq DESC LIMIT 100", d.ID, before, before)
	defer rows.Close()
	events := []M{}
	for rows.Next() {
		var stamp, ver, ev, actor string
		var seq, n int64
		must(rows.Scan(&seq, &stamp, &ver, &ev, &actor, &n))
		events = append(events, M{"seq": seq, "at": stamp, "version_id": ver, "action": ev, "actor": actor, "bytes": n})
	}
	must(rows.Err())
	m["events"] = events
	return m
}

var packagePattern = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")

func (c *center) create(tx *sql.Tx, s scope, body []byte) M {
	var in struct {
		Shop    string `json:"shop_id"`
		Number  string `json:"order_no"`
		Key     string `json:"order_key"`
		Package string `json:"package_key"`
		Kind    string `json:"kind"`
		Test    bool   `json:"test"`
		History bool   `json:"historical_confirmed"`
	}
	parse(body, &in)
	if in.Package == "" {
		in.Package = "bundle"
	}
	d := delivery{ID: id("del_"), Shop: in.Shop, Number: in.Number, Key: in.Key, Kind: in.Kind, Test: in.Test, Package: in.Package, Token: id("")}
	c.access(s, d)
	check(d.Key != "" && orderKey(d.Shop, d.Number) == d.Key && packagePattern.MatchString(d.Package), 422, "订单归属或分包编号不匹配")
	var k string
	e := tx.QueryRow("SELECT id FROM deliveries WHERE store=? AND okey=? AND package=? AND kind=? AND test=?", d.Shop, d.Key, d.Package, d.Kind, d.Test).Scan(&k)
	if e == nil {
		return view(tx, getD(tx, k))
	}
	if e != sql.ErrNoRows {
		must(e)
	}
	event := "create"
	if !d.Test {
		var n int
		must(c.app.db.QueryRow("SELECT count(*) FROM subs WHERE shop=? AND okey=?", d.Shop, d.Key).Scan(&n))
		if n == 0 {
			check(in.History, 422, "历史订单需明确确认")
			event = "historical"
		}
	}
	execSQL(tx, "INSERT INTO deliveries VALUES(?,?,?,?,?,?,?,?)", d.ID, d.Shop, d.Key, d.Package, d.Kind, d.Test, d.Token, encode(d))
	audit(tx, d, "", event, s.role, 0)
	return view(tx, d)
}
func (c *center) change(tx *sql.Tx, r *http.Request, p []string, s scope, body []byte) M {
	canUpload := s.role == "upload" || s.role == "test"
	admin := s.role == "admin"
	if len(p) == 1 && r.Method == "POST" {
		check(canUpload, 403, "需要上传权限")
		return c.create(tx, s, body)
	}
	if p[0] == "uploads" && len(p) >= 3 {
		check(canUpload, 403, "需要上传权限")
		v := getV(tx, p[1])
		d := getD(tx, v.Owner)
		c.access(s, d)
		return c.receive(tx, d, v, r, p, body, s.role)
	}
	check(len(p) == 3 && r.Method == "POST" && p[0] == "deliveries", 404, "接口不存在")
	d := getD(tx, p[1])
	c.access(s, d)
	op := p[2]
	if op == "uploads" {
		check(canUpload, 403, "需要上传权限")
		return c.reserve(tx, d, body, s.role)
	}
	check(admin || s.role == "publish" || s.role == "test", 403, "无发布或取码权限")
	var in struct {
		Revision  *int   `json:"revision"`
		Version   string `json:"version_id"`
		Hash      string `json:"sha256"`
		Days      int    `json:"days"`
		Approval  string `json:"approval_id"`
		Reviewed  bool   `json:"reviewed"`
		Accepted  bool   `json:"accepted"`
		Active    bool   `json:"not_cancelled"`
		Confirmed bool   `json:"manifest_confirmed"`
		Unchanged bool   `json:"unchanged"`
		Marked    bool   `json:"watermarked"`
		Total     int64  `json:"total_fen"`
		Paid      int64  `json:"paid_fen"`
	}
	parse(body, &in)
	check(in.Revision != nil && *in.Revision == d.Rev, 409, "版本已变化，请刷新后重新确认")
	switch op {
	case "publish", "rollback":
		check(admin == (op == "rollback"), 403, "只允许电脑发布或后台回退")
		v := getV(tx, in.Version)
		check(v.Owner == d.ID && v.ID != "", 422, "版本不属于此交付")
		if op == "publish" {
			check(v.State == "ready" && in.Hash == v.Hash, 409, "版本未就绪或摘要不符")
			check(strings.TrimSpace(in.Approval) != "" && len(in.Approval) <= 128 && in.Active && in.Confirmed && in.Unchanged, 403, "缺少本机清单核准")
			if d.Kind == "final" {
				check(in.Reviewed && in.Accepted && in.Total > 0 && in.Paid >= in.Total, 403, "定稿复核、验收或实收条件不满足")
			} else {
				check(in.Marked, 403, "预览必须声明已加水印")
			}
			approvalKey := digest(encode([]string{d.ID, in.Approval}))
			var used int
			must(tx.QueryRow("SELECT count(*) FROM approvals WHERE key=?", approvalKey).Scan(&used))
			check(used == 0, 409, "核准编号已被其他版本使用")
			execSQL(tx, "INSERT INTO approvals VALUES(?,?)", approvalKey, v.ID)
			v.Published = now()
			v.State = "published"
			saveV(tx, v)
		} else {
			check(v.Published != "" && v.State == "published" && d.Current != v.ID, 409, "仅可回退到已发布历史版本")
		}
		c.verifyStored(v)
		if d.Current == "" {
			c.resetCode(&d)
			d.Expires = time.Now().In(zone).AddDate(0, 0, c.Delivery.Days).Format(time.RFC3339)
		}
		d.Current = v.ID
		d.Changed = now()
	case "info", "link":
		check(d.state() == "active", 410, "链接未发布、已过期或已撤销")
		out := view(tx, d)
		out["url"] = requestOrigin(r) + "/d/" + d.Token
		if op == "info" {
			out["code"] = string(c.unseal(d.Code, d.ID))
		}
		audit(tx, d, d.Current, op, s.role, 0)
		return out
	case "copied", "sent", "received":
		check(d.Current != "", 409, "尚未发布")
		audit(tx, d, d.Current, op, s.role, 0)
		return view(tx, d)
	default:
		check(admin, 403, "仅限商家后台")
		check(d.Current != "", 409, "尚未发布")
		switch op {
		case "extend":
			check(!d.Revoked && in.Days > 0 && in.Days <= 365, 409, "撤销后请换链接，延期范围为 1 至 365 天")
			t, e := time.Parse(time.RFC3339, d.Expires)
			must(e)
			if t.Before(time.Now()) {
				t = time.Now()
			}
			d.Expires = t.In(zone).AddDate(0, 0, in.Days).Format(time.RFC3339)
		case "revoke":
			d.Revoked = true
		case "recode":
			c.resetCode(&d)
		case "rotate":
			d.Token = id("")
			c.resetCode(&d)
			d.Revoked = false
		default:
			check(false, 404, "操作不存在")
		}
	}
	d.Rev++
	saveD(tx, d)
	audit(tx, d, d.Current, op, s.role, 0)
	out := view(tx, d)
	if op == "publish" {
		out["url"] = requestOrigin(r) + "/d/" + d.Token
		out["info_path"] = "/api/v1/deliveries/" + d.ID + "/info"
	}
	return out
}
