package main

import (
	"archive/zip"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var hexSHA = regexp.MustCompile("^[0-9a-f]{64}$")

func (c *center) path(v version, stage bool) string {
	sub := "objects"
	if stage {
		sub = "staging"
	}
	return filepath.Join(c.dir, sub, v.ID)
}
func (c *center) usage(tx *sql.Tx) M {
	rows := rowsOf(tx, "SELECT v.doc,d.doc FROM versions v JOIN deliveries d ON d.id=v.owner")
	defer rows.Close()
	var current, history, staging, ready, pending int64
	for rows.Next() {
		var vb, db []byte
		must(rows.Scan(&vb, &db))
		var v version
		var d delivery
		must(json.Unmarshal(vb, &v))
		must(json.Unmarshal(db, &d))
		switch v.State {
		case "uploading":
			staging += v.Offset
			pending += v.Size - v.Offset
		case "ready":
			ready += v.Size
		case "published":
			if d.Current == v.ID {
				current += v.Size
			} else {
				history += v.Size
			}
		}
	}
	must(rows.Err())
	used := current + history + ready + staging + pending
	inbox, free, e := c.app.capacity()
	must(e)
	var received int64
	must(c.app.db.QueryRow("SELECT coalesce(sum(size),0) FROM files WHERE sub<>''").Scan(&received))
	protected := c.ReserveMiB*MiB + max(int64(0), c.QuotaMiB*MiB-received)
	var traffic int64
	must(tx.QueryRow("SELECT coalesce(sum(bytes),0) FROM traffic WHERE day=?", now()[:10]).Scan(&traffic))
	return M{"current": current, "history": history, "ready": ready, "temporary": staging, "reserved": pending, "merge": 0, "inbox": inbox, "used": used, "quota": c.Delivery.QuotaMiB * MiB, "free": free, "available": min(c.Delivery.QuotaMiB*MiB-used, free-protected-pending), "daily_reserved": traffic}
}
func (c *center) reserve(tx *sql.Tx, d delivery, data []byte, role string) M {
	var in struct {
		Label string `json:"version"`
		Name  string `json:"filename"`
		Size  int64  `json:"size_bytes"`
		Hash  string `json:"sha256"`
	}
	parse(data, &in)
	ext := strings.ToLower(filepath.Ext(in.Name))
	check(validName(in.Name) && ((d.Kind == "final" && ext == ".zip") || (d.Kind == "preview" && (ext == ".pdf" || ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp"))), 415, "文件类型不符合交付用途")
	check(in.Size > 0 && in.Size <= c.Delivery.FileMiB*MiB, 413, "交付文件超出限制")
	check(hexSHA.MatchString(in.Hash) && strings.TrimSpace(in.Label) != "" && len(in.Label) <= 96, 400, "请提供版本号和 SHA-256")
	for _, v := range versions(tx, d.ID) {
		if v.Label == in.Label && v.State != "expired" {
			check(v.Name == in.Name && v.Hash == in.Hash && v.Size == in.Size, 409, "该版本号已用于不同文件")
			return v.view()
		}
	}
	check(c.usage(tx)["available"].(int64) >= in.Size, 507, "交付空间不足，已保留收件容量")
	v := version{ID: id("ver_"), Owner: d.ID, Label: in.Label, Name: in.Name, Hash: in.Hash, Created: now(), Size: in.Size, Until: time.Now().In(zone).Add(24 * time.Hour).Format(time.RFC3339), State: "uploading"}
	saveV(tx, v)
	audit(tx, d, v.ID, "upload", role, 0)
	return v.view()
}
func (c *center) receive(tx *sql.Tx, d delivery, v version, r *http.Request, p []string, data []byte, role string) M {
	if v.State == "ready" || v.State == "published" {
		check(len(p) == 3 && p[2] == "complete" && r.Method == "POST", 409, "文件已封存")
		return v.view()
	}
	check(v.State == "uploading" && v.Until > now(), 410, "临时上传已过期")
	stage, dest := c.path(v, true), c.path(v, false)
	if r.Method == "PUT" && len(p) == 4 && p[2] == "parts" {
		part, e := strconv.ParseInt(p[3], 10, 32)
		start := part * chunk
		check(e == nil && part >= 0 && start < v.Size && int64(len(data)) == min(int64(chunk), v.Size-start) && r.Header.Get("Content-Range") == fmt.Sprintf("bytes %d-%d/%d", start, start+int64(len(data))-1, v.Size), 400, "分片范围不正确")
		hash := digest(data)
		check(hash == r.Header.Get("X-Part-SHA256"), 422, "分片摘要错误")
		check(start <= v.Offset, 409, "缺少前序分片")
		if start < v.Offset {
			f, e := os.Open(stage)
			must(e)
			defer f.Close()
			b := make([]byte, len(data))
			_, e = f.ReadAt(b, start)
			must(e)
			check(digest(b) == hash, 409, "重复分片内容不一致")
			return v.view()
		}
		check(c.usage(tx)["available"].(int64) >= 0, 507, "空间不足，已保留收件容量")
		f, e := os.OpenFile(stage, os.O_CREATE|os.O_RDWR, 0600)
		must(e)
		defer f.Close()
		st, e := f.Stat()
		must(e)
		check(st.Size() >= start, 409, "临时文件缺失，请重新上传")
		_, e = f.WriteAt(data, start)
		if e == nil {
			e = f.Sync()
		}
		check(e == nil, 507, "写入失败，可重试")
		v.Offset += int64(len(data))
		v.Until = time.Now().In(zone).Add(24 * time.Hour).Format(time.RFC3339)
		saveV(tx, v)
		return v.view()
	}
	check(len(p) == 3 && p[2] == "complete" && r.Method == "POST", 404, "接口不存在")
	check(v.Offset == v.Size, 409, "分片不全，请继续上传")
	// A crash after rename and before transaction commit is recoverable.
	_, e := os.Stat(dest)
	if os.IsNotExist(e) {
		validFile(stage, v, true)
		must(os.Rename(stage, dest))
	} else {
		must(e)
		validFile(dest, v, true)
	}
	v.Ready = now()
	v.State = "ready"
	v.Until = ""
	saveV(tx, v)
	audit(tx, d, v.ID, "ready", role, v.Size)
	return v.view()
}
func (c *center) verifyStored(v version) { validFile(c.path(v, false), v, false) }
func validFile(path string, v version, format bool) {
	f, e := os.Open(path)
	check(e == nil, 409, "文件缺失")
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	must(e)
	check(n == v.Size && fmt.Sprintf("%x", h.Sum(nil)) == v.Hash, 422, "文件摘要不符，请建立新版本")
	if !format {
		return
	}
	ext := strings.ToLower(filepath.Ext(v.Name))
	if ext == ".zip" {
		z, e := zip.NewReader(f, v.Size)
		check(e == nil && len(z.File) > 0, 415, "请提供完整的 ZIP")
		return
	}
	b := make([]byte, 512)
	nread, _ := f.ReadAt(b, 0)
	types := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".pdf": "application/pdf"}
	check(http.DetectContentType(b[:nread]) == types[ext], 415, "预览文件类型与内容不符")
}
func (c *center) expire() {
	defer func() {
		if recover() != nil {
			log.Print("delivery staging cleanup deferred")
		}
	}()
	tx, e := c.db.Begin()
	must(e)
	defer tx.Rollback()
	rows := rowsOf(tx, "SELECT doc FROM versions")
	defer rows.Close()
	var old []version
	for rows.Next() {
		var b []byte
		var v version
		must(rows.Scan(&b))
		must(json.Unmarshal(b, &v))
		if v.State == "uploading" && v.Until <= now() {
			old = append(old, v)
		}
	}
	must(rows.Err())
	rows.Close()
	for _, v := range old {
		for _, stage := range []bool{true, false} {
			e = os.Remove(c.path(v, stage))
			if e != nil && !os.IsNotExist(e) {
				must(e)
			}
		}
		v.State = "expired"
		saveV(tx, v)
		audit(tx, getD(tx, v.Owner), v.ID, "expired_upload", "server", 0)
	}
	must(tx.Commit())
}
