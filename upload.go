package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const formats = "png jpg jpeg heic webp gif bmp tif tiff pdf doc docx xls xlsx ppt pptx txt csv dwg dxf step stp igs iges sldprt sldasm prt zip rar 7z mp4 mov mp3 wav m4a md rtf wps et psd ai stl ipt idw"

var reserved = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])$`)
var orderPattern = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9][\p{Han}a-zA-Z0-9_-]*$`)
var digits = regexp.MustCompile(`^[0-9]{1,4}$`)
var noncePattern = regexp.MustCompile(`^[a-f0-9]{32,64}$`)
var filePattern = regexp.MustCompile(`^file_[a-f0-9]{32}$`)

func validName(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 255 || strings.ContainsAny(s, "/\\:*?\"<>|") || strings.IndexFunc(s, unicode.IsControl) >= 0 || reserved.MatchString(strings.TrimSpace(strings.Split(s, ".")[0])) {
		return false
	}
	ext := strings.LastIndexByte(s, '.')
	if ext <= 0 || strings.Contains(s[ext:], " ") {
		return false
	}
	return strings.Contains(" "+formats+" ", " "+strings.ToLower(s[ext+1:])+" ")
}
func orderKey(shop, no string) string {
	k := strings.TrimSpace(no)
	if !orderPattern.MatchString(k) {
		return ""
	}
	k = strings.ToUpper(k)
	if reserved.MatchString(k) || strings.HasPrefix(k, "分店02-") {
		return ""
	}
	if shop == "branch02" {
		k = "分店02-" + k
	}
	if utf8.RuneCountInString(k) > 48 {
		return ""
	}
	return k
}

type File struct {
	ID    string `json:"file_id"`
	Name  string `json:"original_name"`
	Size  int64  `json:"size_bytes"`
	Hash  string `json:"sha256"`
	State string `json:"state"`
}

func (a *app) object(key string) string { return filepath.Join(a.dir, "objects", key) }
func (a *app) capacity() (int64, int64, error) {
	var n int64
	e := a.db.QueryRow("SELECT coalesce(sum(size),0) FROM files WHERE state='available'").Scan(&n)
	return n, freeBytes(a.dir), e
}
func (a *app) space(w http.ResponseWriter, size int64) bool {
	if freeBytes(a.dir) < a.ReserveMiB*MiB+size {
		fail(w, 507, "店铺存储空间不足，请联系商家")
		return false
	}
	return true
}
func (a *app) cleanup() {
	a.write.Lock()
	defer a.write.Unlock()
	rows, e := a.db.Query("SELECT id FROM files WHERE sub='' AND touched<?", time.Now().Add(-time.Duration(a.TempHours)*time.Hour).Unix())
	if e != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			ids = append(ids, k)
		}
	}
	rows.Close()
	for _, k := range ids {
		a.discard(k)
	}
}
func (a *app) discard(k string) error {
	if e := os.Remove(a.object(k)); e != nil && !os.IsNotExist(e) {
		return e
	}
	_, e := a.db.Exec("DELETE FROM files WHERE id=? AND sub=''", k)
	return e
}

var intakeToken = regexp.MustCompile("^[0-9a-f]{32}$")

// Chat apps may insert whitespace or copy sentence punctuation with a link.
// Normalize page navigations only. Never guess a missing token or a shop.
func (a *app) intakePage(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.URL.Path, "/s/")
	token := strings.Map(func(c rune) rune {
		if unicode.IsSpace(c) || strings.ContainsRune("\u200b\u200c\u200d\u2060\ufeff", c) {
			return -1
		}
		if c >= 'A' && c <= 'F' {
			return c + ('a' - 'A')
		}
		return c
	}, raw)
	token = strings.TrimRight(token, "/.,;!?，。；！？、）】》」』”’)]>\"'")
	reason := "invalid_format"
	status := http.StatusNotFound
	if intakeToken.MatchString(token) {
		var active bool
		err := a.db.QueryRow("SELECT active FROM shops WHERE token=?", token).Scan(&active)
		switch {
		case err == sql.ErrNoRows:
			reason = "unknown_token"
		case err != nil:
			reason, status = "lookup_error", http.StatusServiceUnavailable
		case !active:
			reason = "paused"
		default:
			// The form derives its upload and consultation paths from location.pathname.
			if path := "/s/" + token; r.URL.EscapedPath() != path {
				http.Redirect(w, r, path, http.StatusFound)
				return
			}
			http.ServeFileFS(w, r, pages, "web/form.html")
			return
		}
	}
	requestID := w.Header().Get("X-Request-ID")
	log.Printf("intake_page request_id=%s status=%d reason=%s", requestID, status, reason)
	if !strings.Contains(r.Header.Get("Accept"), "text/html") && r.Header.Get("Sec-Fetch-Dest") != "document" {
		if status == http.StatusServiceUnavailable {
			fail(w, status, "收件服务暂时不可用，请稍后再试")
		} else {
			missing(w)
		}
		return
	}
	guide := "请重新扫描商家发来的收件二维码，或复制完整链接到浏览器打开。"
	if status == http.StatusServiceUnavailable {
		guide = "收件服务暂时不可用，请稍后刷新页面。"
	}
	page, err := pages.ReadFile("web/entry-error.html")
	if err != nil {
		internal(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, strings.NewReplacer("{{guide}}", guide, "{{request_id}}", html.EscapeString(requestID)).Replace(string(page)))
}

func (a *app) public(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/s/"), "/")
	if r.Method == "GET" && !(len(parts) == 2 && parts[1] == "info") {
		a.intakePage(w, r)
		return
	}
	entry := parts[0]
	var shop, name string
	if a.db.QueryRow("SELECT id,name FROM shops WHERE token=? AND active=1", entry).Scan(&shop, &name) != nil {
		missing(w)
		return
	}
	if len(parts) != 2 {
		missing(w)
		return
	}
	if parts[1] == "info" && r.Method == "GET" {
		ok(w, M{"shop_id": shop, "support": a.help != nil && a.help.cfg.Shops[shop] == "open", "shop": name, "file": a.FileMiB, "total": a.TotalMiB, "count": a.Count, "chunk": chunk, "formats": formats, "contact": a.Contact, "retention": a.Retention})
		return
	}
	if r.Method != "POST" {
		missing(w)
		return
	}
	if parts[1] != "chunk" && !a.allow(r, "start", 100) {
		busy(w)
		return
	}
	switch parts[1] {
	case "new":
		if !a.allow(r, "files", 40) {
			busy(w)
			return
		}
		var f File
		if !read(w, r, &f) {
			return
		}
		if !validName(f.Name) {
			fail(w, 400, "文件名含特殊字符、过长或格式不支持，请检查后重新选择")
			return
		}
		if f.Size < 1 || f.Size > a.FileMiB*MiB {
			fail(w, 413, "文件为空或超过单个文件限制")
			return
		}
		a.write.Lock()
		defer a.write.Unlock()
		used, free, e := a.capacity()
		if e != nil {
			internal(w)
			return
		}
		var pending int64
		if a.db.QueryRow("SELECT coalesce(sum(size),0) FROM files WHERE sub=''").Scan(&pending) != nil {
			internal(w)
			return
		}
		if used+f.Size > a.QuotaMiB*MiB || free < pending+f.Size+a.ReserveMiB*MiB {
			fail(w, 507, "店铺存储空间不足，请联系商家")
			return
		}
		key := id("file_")
		if _, e = a.db.Exec("INSERT INTO files(id,entry,name,size,touched) VALUES(?,?,?,?,?)", key, entry, f.Name, f.Size, time.Now().Unix()); e != nil {
			internal(w)
			return
		}
		ok(w, M{"file_id": key})
	case "chunk", "remove", "offset":
		k := r.URL.Query().Get("id")
		if !filePattern.MatchString(k) {
			missing(w)
			return
		}
		if !a.slot(w) {
			return
		}
		defer a.release()
		var data []byte
		if parts[1] == "chunk" {
			var err error
			data, err = io.ReadAll(http.MaxBytesReader(w, r.Body, chunk))
			if err != nil || len(data) == 0 {
				fail(w, 413, "分片不完整或过大")
				return
			}
		}
		a.write.Lock()
		defer a.write.Unlock()
		var size int64
		var hash string
		if a.db.QueryRow("SELECT size,hash FROM files WHERE id=? AND entry=? AND sub=''", k, entry).Scan(&size, &hash) != nil {
			fail(w, 410, "临时文件已过期，请重试")
			return
		}
		if parts[1] == "remove" {
			if a.discard(k) != nil {
				internal(w)
				return
			}
			ok(w, M{"ok": true})
			return
		}
		path := a.object(k)
		var off int64
		if info, e := os.Stat(path); e == nil {
			off = info.Size()
		} else if !os.IsNotExist(e) {
			internal(w)
			return
		}
		if off < size && parts[1] == "chunk" {
			n, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
			if err != nil || n != off || n+int64(len(data)) > size {
				fail(w, 409, "分片位置已变化，请重试")
				return
			}
			if !a.space(w, int64(len(data))) {
				return
			}
			f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
			if e != nil {
				internal(w)
				return
			}
			_, e = f.Write(data)
			if e == nil {
				e = f.Sync()
			}
			ce := f.Close()
			if e != nil || ce != nil {
				fail(w, 507, "文件写入失败，请重试")
				return
			}
			off += int64(len(data))
		}
		if off == size && hash == "" {
			f, e := os.OpenFile(path, os.O_RDWR, 0600)
			if e != nil {
				internal(w)
				return
			}
			h := sha256.New()
			n, e := io.Copy(h, f)
			se := f.Sync()
			f.Close()
			if e != nil || se != nil || n != size {
				internal(w)
				return
			}
			hash = fmt.Sprintf("%x", h.Sum(nil))
		}
		if _, e := a.db.Exec("UPDATE files SET hash=?,touched=? WHERE id=?", hash, time.Now().Unix(), k); e != nil {
			internal(w)
			return
		}
		ok(w, M{"offset": off, "complete": off == size && hash != ""})
	case "submit":
		if !a.allow(r, "submit", 15) {
			busy(w)
			return
		}
		a.submit(w, r, entry, shop)
	default:
		missing(w)
	}
}

type submission struct {
	Nonce        string   `json:"nonce"`
	Number       string   `json:"order_no"`
	Batch        string   `json:"batch"`
	Requirements string   `json:"requirements"`
	Files        []string `json:"files"`
}

func receipt(w http.ResponseWriter, sid, no, batch, stamp string, n int) {
	ok(w, M{"submission_id": sid, "order_no": no, "batch": batch, "submitted_at": stamp, "file_count": n})
}
func (a *app) submit(w http.ResponseWriter, r *http.Request, entry, shop string) {
	var s submission
	if !read(w, r, &s) {
		return
	}
	a.commitSubmission(w, s, entry, shop)
}
func (a *app) commitSubmission(w http.ResponseWriter, s submission, entry, shop string) {
	key := orderKey(shop, s.Number)
	if key == "" {
		fail(w, 400, "请检查订单号。以中文、字母或数字开头，可含 - 和 _，请勿加店铺前缀或使用设备保留名。含店铺前缀最多 48 字。")
		return
	}
	b, _ := strconv.Atoi(s.Batch)
	if !digits.MatchString(s.Batch) || b < 1 {
		fail(w, 400, "批次请填 1 至 9999")
		return
	}
	batch := fmt.Sprintf("%02d", b)
	if strings.TrimSpace(s.Requirements) == "" || utf8.RuneCountInString(s.Requirements) > 10000 || strings.ContainsRune(s.Requirements, 0) {
		fail(w, 400, "请填写本次要求，最多 10000 字")
		return
	}
	if int64(len(s.Files)) > a.Count || !noncePattern.MatchString(s.Nonce) {
		fail(w, 400, "附件数量或提交标识不正确")
		return
	}
	data, _ := json.Marshal(s)
	fp := digest(data)
	a.write.Lock()
	defer a.write.Unlock()
	// Reading the request body may have taken minutes. Recheck after any
	// concurrent shop rotation or pause before committing an order.
	var active int
	if a.db.QueryRow("SELECT active FROM shops WHERE id=? AND token=?", shop, entry).Scan(&active) != nil || active != 1 {
		missing(w)
		return
	}
	tx, e := a.db.Begin()
	if e != nil {
		internal(w)
		return
	}
	defer tx.Rollback()
	var sid, stamp, prev string
	e = tx.QueryRow("SELECT id,stamp,fingerprint FROM subs WHERE shop=? AND nonce=?", shop, s.Nonce).Scan(&sid, &stamp, &prev)
	if e == nil {
		if fp != prev {
			fail(w, 409, "这次提交已经收到，请核实回执后另开一次补交")
			return
		}
		receipt(w, sid, s.Number, batch, stamp, len(s.Files))
		return
	}
	if e != sql.ErrNoRows {
		internal(w)
		return
	}
	if !a.space(w, MiB) {
		return
	}
	sid = id("sub_")
	stamp = now()
	var total int64
	for _, k := range s.Files {
		var n int64
		if !filePattern.MatchString(k) || tx.QueryRow("SELECT size FROM files WHERE id=? AND entry=? AND sub='' AND hash<>''", k, entry).Scan(&n) != nil {
			fail(w, 409, "存在未传完或失效的附件，请重试")
			return
		}
		st, e := os.Stat(a.object(k))
		if e != nil || st.Size() != n {
			fail(w, 409, "附件不完整，请重新上传")
			return
		}
		total += n
		if total > a.TotalMiB*MiB {
			fail(w, 413, "本次文件合计过大，请分批提交")
			return
		}
		if _, e = tx.Exec("UPDATE files SET sub=? WHERE id=?", sid, k); e != nil {
			internal(w)
			return
		}
	}
	var dup, maxBatch int
	var last string
	if tx.QueryRow("SELECT count(CASE WHEN batch=? THEN 1 END),coalesce(max(CAST(batch AS INTEGER)),0),coalesce(max(stamp),'') FROM subs WHERE shop=? AND okey=?", batch, shop, key).Scan(&dup, &maxBatch, &last) != nil {
		internal(w)
		return
	}
	flags := []string{}
	if dup > 0 {
		flags = append(flags, "同批重复，待核对")
	}
	if b > maxBatch+1 {
		flags = append(flags, "批次跳号")
	}
	if b < maxBatch {
		flags = append(flags, "批次回退")
	}
	if last != "" && last < time.Now().In(zone).AddDate(0, 0, -30).Format(time.RFC3339) {
		flags = append(flags, "旧单号再次使用")
	}
	_, e = tx.Exec("INSERT INTO subs(id,shop,number,okey,batch,raw,req,stamp,nonce,fingerprint,flags,review,updated) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", sid, shop, s.Number, key, batch, s.Batch, s.Requirements, stamp, s.Nonce, fp, strings.Join(flags, "|"), len(flags) > 0, stamp)
	if e != nil || tx.Commit() != nil {
		internal(w)
		return
	}
	receipt(w, sid, s.Number, batch, stamp, len(s.Files))
}
