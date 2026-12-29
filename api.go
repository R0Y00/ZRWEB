package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	qr "github.com/skip2/go-qrcode"
)

type Shop struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Active bool   `json:"active"`
	Orders int    `json:"orders"`
	Today  int    `json:"today"`
}

func (a *app) shops(origin string) []Shop {
	rows, e := a.db.Query(`SELECT id,name,token,active,
 (SELECT count(*) FROM (SELECT min(stamp) t FROM subs WHERE shop=shops.id GROUP BY okey) WHERE t>=?),
 (SELECT count(*) FROM subs WHERE shop=shops.id AND stamp>=?) FROM shops ORDER BY rowid`, now()[:10], now()[:10])
	if e != nil {
		return nil
	}
	defer rows.Close()
	list := []Shop{}
	for rows.Next() {
		var s Shop
		var token string
		if rows.Scan(&s.ID, &s.Name, &token, &s.Active, &s.Orders, &s.Today) != nil {
			return nil
		}
		s.URL = origin + "/s/" + token
		list = append(list, s)
	}
	return list
}
func (a *app) manage(w http.ResponseWriter, r *http.Request, origin string) {
	p := strings.TrimPrefix(r.URL.Path, "/manage/")
	post := r.Method == "POST"
	if post && r.Header.Get("X-Inbox") != "1" {
		fail(w, 403, "来源无效")
		return
	}
	cookie := func(v string, age int) {
		http.SetCookie(w, &http.Cookie{Name: "zr_session", Value: v, Path: "/manage", Secure: strings.HasPrefix(origin, "https:"), HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: age})
	}
	if p == "login" && post {
		if !a.allow(r, "login", 8) {
			busy(w)
			return
		}
		var v struct{ Password string }
		if !read(w, r, &v) {
			return
		}
		staff := a.help != nil && equal(v.Password, a.help.staffPass)
		if !staff && !equal(v.Password, a.pass) {
			fail(w, 401, "管理密码不正确")
			return
		}
		k := id("")
		if staff {
			k = "staff_" + k
		}
		a.mu.Lock()
		for t, end := range a.sessions {
			if time.Now().After(end) {
				delete(a.sessions, t)
			}
		}
		a.sessions[origin+"/"+k] = time.Now().Add(12 * time.Hour)
		a.mu.Unlock()
		cookie(k, 43200)
		ok(w, M{"ok": true})
		return
	}
	c, e := r.Cookie("zr_session")
	if e != nil {
		fail(w, 401, "请登录")
		return
	}
	a.mu.Lock()
	valid := time.Now().Before(a.sessions[origin+"/"+c.Value])
	if post && p == "logout" {
		delete(a.sessions, origin+"/"+c.Value)
	}
	a.mu.Unlock()
	if !valid {
		fail(w, 401, "请重新登录")
		return
	}
	if strings.HasPrefix(c.Value, "staff_") && !(post && p == "logout") && !strings.HasPrefix(p, "support/") {
		if p == "dashboard" && !post && a.help != nil {
			ok(w, M{"support": true, "staff_only": true, "delivery": false, "order_desk": a.deskShops()})
		} else {
			fail(w, 403, "仅限客服工作台")
		}
		return
	}
	if strings.HasPrefix(p, "deliveries") {
		if a.center == nil {
			missing(w)
			return
		}
		a.center.route(w, r, true)
		return
	}
	if strings.HasPrefix(p, "support/") {
		if a.help == nil {
			missing(w)
			return
		}
		a.help.handle(w, r, digest([]byte(c.Value)))
		return
	}
	q := r.URL.Query()
	if post {
		if p == "logout" {
			cookie("", -1)
			ok(w, M{"ok": true})
			return
		}
		if p != "action" {
			missing(w)
			return
		}
		var v struct{ ID, Action string }
		if !read(w, r, &v) {
			return
		}
		a.write.Lock()
		defer a.write.Unlock()
		tx, e := a.db.Begin()
		if e != nil {
			internal(w)
			return
		}
		defer tx.Rollback()
		var res sql.Result
		switch v.Action {
		case "pause", "enable":
			res, e = tx.Exec("UPDATE shops SET active=? WHERE id=?", v.Action == "enable", v.ID)
		case "rotate":
			res, e = tx.Exec("UPDATE shops SET token=? WHERE id=?", id(""), v.ID)
		case "retry":
			res, e = tx.Exec("UPDATE subs SET state='received',ack='',reason='',updated=? WHERE id=? AND state<>'cleaned'", now(), v.ID)
		case "resolve", "review":
			res, e = tx.Exec("UPDATE subs SET review=? WHERE id=?", v.Action == "review", v.ID)
		default:
			missing(w)
			return
		}
		if e != nil {
			internal(w)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			missing(w)
			return
		}
		if _, e = tx.Exec("INSERT INTO events(stamp,subject,action) VALUES(?,?,?)", now(), v.ID, v.Action); e != nil || tx.Commit() != nil {
			internal(w)
			return
		}
		ok(w, M{"ok": true})
		return
	}
	switch p {
	case "dashboard":
		used, free, e := a.capacity()
		if e != nil {
			internal(w)
			return
		}
		shops := a.shops(origin)
		if shops == nil {
			internal(w)
			return
		}
		events := []M{}
		rows, e := a.db.Query("SELECT stamp,subject,action FROM events ORDER BY seq DESC LIMIT 60")
		if e != nil {
			internal(w)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var t, k, s string
			if rows.Scan(&t, &k, &s) != nil {
				internal(w)
				return
			}
			events = append(events, M{"time": t, "id": k, "action": s})
		}
		ok(w, M{"support": a.help != nil, "delivery": a.center != nil, "order_desk": a.deskShops(), "shops": shops, "used": used, "free": free, "quota": a.QuotaMiB * MiB, "warning": used*10 >= a.QuotaMiB*MiB*8 || free < (a.ReserveMiB+a.TotalMiB)*MiB, "events": events})
	case "qr":
		for _, s := range a.shops(origin) {
			if s.ID == q.Get("shop") {
				png, e := qr.Encode(s.URL, qr.Medium, 512)
				if e != nil {
					internal(w)
					return
				}
				w.Header().Set("Content-Type", "image/png")
				w.Write(png)
				return
			}
		}
		missing(w)
	case "orders":
		a.orders(w, r)
	case "details":
		if q.Get("key") == "" {
			missing(w)
			return
		}
		list, e := a.collect("SELECT seq,id FROM subs WHERE okey=? ORDER BY seq DESC", q.Get("key"))
		if e != nil {
			internal(w)
			return
		}
		ok(w, M{"source": "zrweb", "items": list})
	default:
		if strings.HasPrefix(p, "files/") {
			a.download(w, r, strings.TrimPrefix(p, "files/"))
			return
		}
		missing(w)
	}
}
func (a *app) orders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 0 {
		page = 0
	}
	sqlText := `WITH hits AS (SELECT okey FROM subs WHERE 1=1`
	args := []any{}
	for _, v := range [][2]string{{"shop", "shop=?"}, {"q", "substr(okey,-length(?))=?"}, {"date", "substr(stamp,1,10)=?"}, {"state", "state=?"}} {
		val := strings.ToUpper(strings.TrimSpace(q.Get(v[0])))
		if val == "" {
			continue
		}
		if v[0] == "state" && val == "REVIEW" {
			sqlText += " AND review=1"
			continue
		}
		if v[0] == "state" || v[0] == "shop" {
			val = strings.ToLower(val)
		}
		sqlText += " AND " + v[1]
		args = append(args, val)
		if v[0] == "q" {
			args = append(args, val)
		}
	}
	sqlText += `), groups AS (SELECT okey,max(seq) last,count(*) n,max(review) rev,group_concat(DISTINCT state) states FROM subs WHERE okey IN hits GROUP BY okey ORDER BY last DESC LIMIT 31 OFFSET ?)
 SELECT s.shop,g.okey,s.stamp,s.batch,g.n,g.rev,g.states,count(f.id),coalesce(sum(f.size),0) FROM groups g JOIN subs s ON s.seq=g.last JOIN subs h ON h.okey=g.okey LEFT JOIN files f ON f.sub=h.id GROUP BY g.okey ORDER BY g.last DESC`
	rows, e := a.db.Query(sqlText, append(args, page*30)...)
	if e != nil {
		internal(w)
		return
	}
	defer rows.Close()
	list := []M{}
	for rows.Next() {
		var shop, key, t, b, states string
		var n, rev, c, size int64
		if rows.Scan(&shop, &key, &t, &b, &n, &rev, &states, &c, &size) != nil {
			internal(w)
			return
		}
		list = append(list, M{"shop": shop, "key": key, "stamp": t, "batch": b, "count": n, "review": rev, "states": strings.Split(states, ","), "files": c, "size": size})
	}
	more := len(list) > 30
	if more {
		list = list[:30]
	}
	ok(w, M{"items": list, "has_more": more})
}
func (a *app) detail(id string) (M, error) {
	var shop, no, key, b, raw, req, t, flags, state, reason, updated, ack string
	var review int
	e := a.db.QueryRow("SELECT shop,number,okey,batch,raw,req,stamp,flags,review,state,reason,updated,ack FROM subs WHERE id=?", id).Scan(&shop, &no, &key, &b, &raw, &req, &t, &flags, &review, &state, &reason, &updated, &ack)
	if e != nil {
		return nil, e
	}
	rows, e := a.db.Query("SELECT id,name,size,hash,state FROM files WHERE sub=? ORDER BY rowid", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	files := []File{}
	for rows.Next() {
		var f File
		if e = rows.Scan(&f.ID, &f.Name, &f.Size, &f.Hash, &f.State); e != nil {
			return nil, e
		}
		if f.State == "available" {
			if st, err := os.Stat(a.object(f.ID)); err != nil || st.Size() != f.Size {
				f.State = "missing"
			}
		}
		files = append(files, f)
	}
	fl := []string{}
	if flags != "" {
		fl = strings.Split(flags, "|")
	}
	var confirmation any
	if ack != "" {
		json.Unmarshal([]byte(ack), &confirmation)
	}
	return M{"source": "zrweb", "submission_id": id, "shop_id": shop, "order_no": no, "order_key": key, "batch": b, "batch_raw": raw, "submitted_at": t, "project_name": nil, "deadline": nil, "requirements": req, "flags": fl, "review": review != 0, "state": state, "reason": reason, "updated_at": updated, "ack": confirmation, "files": files, "file_count": len(files)}, rows.Err()
}
func (a *app) collect(query string, args ...any) ([]M, error) {
	rows, e := a.db.Query(query, args...)
	if e != nil {
		return nil, e
	}
	type ref struct {
		seq int64
		id  string
	}
	refs := []ref{}
	for rows.Next() {
		var s ref
		if e = rows.Scan(&s.seq, &s.id); e != nil {
			rows.Close()
			return nil, e
		}
		refs = append(refs, s)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	out := []M{}
	for _, s := range refs {
		m, e := a.detail(s.id)
		if e != nil {
			return nil, e
		}
		m["cursor"] = strconv.FormatInt(s.seq, 10)
		out = append(out, m)
	}
	return out, nil
}
func (a *app) api(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	get := r.Method == "GET"
	if path == "submissions" && get {
		q := r.URL.Query()
		lim, e := strconv.Atoi(q.Get("limit"))
		if q.Get("limit") == "" {
			lim = 100
		} else if e != nil || lim < 1 || lim > 100 {
			fail(w, 400, "limit 应为 1 至 100")
			return
		}
		cur, e := strconv.ParseInt(q.Get("cursor"), 10, 64)
		if q.Get("cursor") != "" && (e != nil || cur < 0) {
			fail(w, 400, "游标无效")
			return
		}
		query := "SELECT seq,id FROM subs WHERE seq>?"
		args := []any{cur}
		for _, v := range [][2]string{{"shop_id", "shop=?"}, {"order_key", "okey=?"}, {"order_no", "trim(number)=?"}, {"from", "stamp>=?"}, {"to", "stamp<?"}} {
			val := q.Get(v[0])
			if val == "" {
				continue
			}
			if v[0] == "from" || v[0] == "to" {
				t, err := time.Parse(time.RFC3339, val)
				if err != nil {
					fail(w, 400, "时间需要带时区")
					return
				}
				val = t.In(zone).Format(time.RFC3339)
			}
			query += " AND " + v[1]
			args = append(args, val)
		}
		switch q.Get("acknowledged") {
		case "false":
			query += " AND ack=''"
		case "true":
			query += " AND ack<>''"
		case "":
		default:
			fail(w, 400, "acknowledged 参数无效")
			return
		}
		items, e := a.collect(query+" ORDER BY seq LIMIT ?", append(args, lim+1)...)
		if e != nil {
			internal(w)
			return
		}
		more := len(items) > lim
		if more {
			items = items[:lim]
		}
		next := strconv.FormatInt(cur, 10)
		if len(items) > 0 {
			next = items[len(items)-1]["cursor"].(string)
		}
		ok(w, M{"items": items, "has_more": more, "next_cursor": next})
		return
	}
	if len(parts) == 3 && parts[0] == "files" && parts[2] == "content" && get {
		a.download(w, r, parts[1])
		return
	}
	if len(parts) >= 2 && parts[0] == "submissions" {
		if len(parts) == 2 && get {
			m, e := a.detail(parts[1])
			if e == sql.ErrNoRows {
				missing(w)
			} else if e != nil {
				internal(w)
			} else {
				ok(w, m)
			}
			return
		}
		if len(parts) == 3 && !get && (parts[2] == "ack" || parts[2] == "status") {
			a.confirm(w, r, parts[1], parts[2])
			return
		}
	}
	missing(w)
}
func (a *app) download(w http.ResponseWriter, r *http.Request, k string) {
	if !a.slot(w) {
		return
	}
	defer a.release()
	var name, state, hash string
	var size int64
	if !filePattern.MatchString(k) || a.db.QueryRow("SELECT name,state,size,hash FROM files WHERE id=? AND sub<>''", k).Scan(&name, &state, &size, &hash) != nil {
		missing(w)
		return
	}
	if state == "cleaned" {
		fail(w, 410, "附件已清理")
		return
	}
	f, e := os.Open(a.object(k))
	if e != nil {
		missing(w)
		return
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || info.Size() != size {
		fail(w, 409, "附件不完整")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("ETag", strconv.Quote(hash))
	http.ServeContent(w, r, "", info.ModTime(), f)
}

type Ack struct {
	ID    string `json:"submission_id"`
	PC    string `json:"computer_id"`
	Time  string `json:"verified_at"`
	Files []File `json:"files"`
}

func (a *app) confirm(w http.ResponseWriter, r *http.Request, k, action string) {
	var ack Ack
	var s struct{ State, Reason string }
	if action == "ack" {
		if !read(w, r, &ack) {
			return
		}
	} else if !read(w, r, &s) {
		return
	}
	a.write.Lock()
	defer a.write.Unlock()
	m, e := a.detail(k)
	if e != nil {
		missing(w)
		return
	}
	payload := ""
	stamp := now()
	if action == "ack" {
		_, e := time.Parse(time.RFC3339, ack.Time)
		if e != nil || ack.ID != k || strings.TrimSpace(ack.PC) == "" || len(ack.PC) > 120 || ack.Files == nil {
			fail(w, 400, "请提供提交号、电脑标识、校验时间及完整清单")
			return
		}
		expected := map[string]File{}
		for _, f := range m["files"].([]File) {
			expected[f.ID] = f
		}
		for _, f := range ack.Files {
			ex, found := expected[f.ID]
			if !found || ex.Size != f.Size || ex.Hash != f.Hash {
				fail(w, 409, "文件清单或校验值不符")
				return
			}
			delete(expected, f.ID)
		}
		if len(expected) > 0 {
			fail(w, 409, "确认缺少文件")
			return
		}
		if m["ack"] != nil {
			ok(w, m["ack"])
			return
		}
		s.State = "verified"
		b, _ := json.Marshal(ack)
		payload = string(b)
	} else {
		if (s.State != "downloading" && s.State != "failed") || len(s.Reason) > 1000 {
			fail(w, 400, "同步状态无效")
			return
		}
		if m["ack"] != nil || m["state"] == "cleaned" {
			fail(w, 409, "记录已确认")
			return
		}
	}
	tx, e := a.db.Begin()
	if e != nil {
		internal(w)
		return
	}
	defer tx.Rollback()
	if _, e = tx.Exec("UPDATE subs SET state=?,reason=?,updated=?,ack=? WHERE id=?", s.State, s.Reason, stamp, payload, k); e != nil {
		internal(w)
		return
	}
	if _, e = tx.Exec("INSERT INTO events(stamp,subject,action) VALUES(?,?,?)", stamp, k, fmt.Sprintf("%s %s", s.State, s.Reason)); e != nil || tx.Commit() != nil {
		internal(w)
		return
	}
	if action == "ack" {
		ok(w, ack)
	} else {
		ok(w, M{"ok": true})
	}
}
