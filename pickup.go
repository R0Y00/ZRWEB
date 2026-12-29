package main

import (
	"encoding/json"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type meter struct {
	http.ResponseWriter
	status int
	bytes  int64
	failed bool
}

func (m *meter) WriteHeader(status int) { m.status = status; m.ResponseWriter.WriteHeader(status) }
func (m *meter) Write(b []byte) (int, error) {
	n, e := m.ResponseWriter.Write(b)
	m.bytes += int64(n)
	if e != nil {
		m.failed = true
	}
	return n, e
}
func (c *center) pickup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/d/"), "/")
	check(len(p) <= 2 && noncePattern.MatchString(p[0]), 404, "取件链接无效")
	verify := len(p) == 2 && p[1] == "verify" && r.Method == "POST"
	var input struct{ Code string }
	if verify {
		check(c.allow(r, "pickup", 12), 429, "尝试过多，请稍后再试")
		if !read(w, r, &input) {
			return
		}
	} else {
		check(r.Method == "GET", 405, "方法无效")
	}
	tx, e := c.db.Begin()
	must(e)
	defer tx.Rollback()
	var d delivery
	must(json.Unmarshal(one(tx, "SELECT doc FROM deliveries WHERE token=?", p[0]), &d))
	check(d.Test || c.Delivery.Mode == "live", 404, "链接无效")
	if len(p) == 1 {
		audit(tx, d, d.Current, "visit", "visitor", 0)
		must(tx.Commit())
		if s := c.app.help; s != nil && s.test == d.Test && s.cfg.Shops[d.Shop] == "open" {
			b, err := pages.ReadFile("web/pickup.html")
			must(err)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(strings.Replace(string(b), "<body>", "<body data-support>", 1)))
			return
		}
		http.ServeFileFS(w, r, pages, "web/pickup.html")
		return
	}
	check(d.state() == "active", 410, "取件链接已过期或已撤销，请联系商家")
	origin := requestOrigin(r)
	grant := func(until string) string {
		return c.mac(strings.Join([]string{origin, d.Token, strconv.Itoa(d.Rev), d.Current, until}, "|"))
	}
	v := getV(tx, d.Current)
	if verify {
		check(c.allow(r, "code"+d.ID, 6), 429, "尝试过多，一分钟后再试")
		check(equal(c.mac("code/"+d.ID+"/"+strings.ToUpper(strings.TrimSpace(input.Code))), d.CodeCheck), 403, "提取码不正确")
		until := strconv.FormatInt(time.Now().Unix()+3600, 10)
		audit(tx, d, v.ID, "verified", "visitor", 0)
		must(tx.Commit())
		http.SetCookie(w, &http.Cookie{Name: "zr_pickup", Value: until + "." + grant(until), Path: "/d/" + d.Token + "/", HttpOnly: true, Secure: strings.HasPrefix(origin, "https:"), SameSite: http.SameSiteStrictMode, MaxAge: 3600})
		if c.app.help != nil && c.app.help.test == d.Test {
			at := now()
			http.SetCookie(w, &http.Cookie{Name: "zr_seen", Value: at + "." + c.mac("support|"+origin+"|"+d.Token+"|"+v.ID+"|"+strconv.Itoa(d.Rev)+"|"+at), Path: "/help/start", HttpOnly: true, Secure: strings.HasPrefix(origin, "https:"), SameSite: http.SameSiteStrictMode, MaxAge: 900})
		}
		key := []rune(strings.TrimSpace(d.Number))
		masked := "••••"
		if len(key) > 4 {
			masked += string(key[len(key)-4:])
		}
		ok(w, M{"shop": map[string]string{"main": "主店", "branch02": "分店02"}[d.Shop], "kind": d.Kind, "order": masked, "version": v.Label, "filename": v.Name, "size_bytes": v.Size, "updated": d.Changed, "expires": d.Expires, "file": v.ID, "test": d.Test})
		return
	}
	check(p[1] == d.Current, 409, "版本已更新，请重新取件")
	cookie, e := r.Cookie("zr_pickup")
	check(e == nil, 403, "请重新输入提取码")
	until, sig, _ := strings.Cut(cookie.Value, ".")
	end, _ := strconv.ParseInt(until, 10, 64)
	check(end > time.Now().Unix() && equal(sig, grant(until)), 403, "授权已失效，请重新取件")
	select {
	case c.transfers <- struct{}{}:
		defer func() { <-c.transfers }()
	default:
		busy(w)
		return
	}
	f, e := os.Open(c.path(v, false))
	check(e == nil, 404, "文件暂不可用")
	defer f.Close()
	st, e := f.Stat()
	check(e == nil && st.Size() == v.Size, 409, "文件不完整，请联系商家")
	check(!strings.Contains(r.Header.Get("Range"), ","), 416, "仅支持单段续传")
	day := now()[:10]
	var used int64
	must(tx.QueryRow("SELECT coalesce(sum(bytes),0) FROM traffic WHERE day=?", day).Scan(&used))
	check(used+v.Size <= c.Delivery.DailyMiB*MiB, 429, "今日下载流量不足，请联系商家")
	execSQL(tx, "INSERT INTO traffic VALUES(?,?) ON CONFLICT(day) DO UPDATE SET bytes=bytes+excluded.bytes", day, v.Size)
	audit(tx, d, v.ID, "start", "visitor", 0)
	must(tx.Commit())
	w.Header().Set("ETag", strconv.Quote(v.ID+"-"+v.Hash))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": v.Name}))
	m := &meter{ResponseWriter: w, status: 200}
	defer func() {
		event := "interrupted"
		if !m.failed && m.status == 200 && m.bytes == v.Size {
			event = "complete"
		} else if length, _ := strconv.ParseInt(w.Header().Get("Content-Length"), 10, 64); !m.failed && m.status == 206 && length == m.bytes {
			event = "range"
		}
		t, e := c.db.Begin()
		must(e)
		defer t.Rollback()
		audit(t, d, v.ID, event, "visitor", m.bytes)
		execSQL(t, "UPDATE traffic SET bytes=bytes-? WHERE day=?", max(int64(0), v.Size-m.bytes), day)
		must(t.Commit())
	}()
	http.ServeContent(m, r, "", time.Time{}, f)
}
