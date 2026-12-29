package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func (h *helpRequest) filePath(k string) string {
	check(strings.HasPrefix(k, "att_") && noncePattern.MatchString(k[4:]), 404, "附件不存在")
	return filepath.Join(h.dir, "files", k)
}
func (h *helpRequest) cleanFiles() {
	rows := rowsOf(h.tx, "SELECT id FROM attachments WHERE message='' AND stamp<?", time.Now().Unix()-86400)
	defer rows.Close()
	var list []string
	for rows.Next() {
		var k string
		must(rows.Scan(&k))
		list = append(list, k)
	}
	must(rows.Err())
	rows.Close()
	for _, k := range list {
		e := os.Remove(h.filePath(k))
		if e == nil || os.IsNotExist(e) {
			execSQL(h.tx, "DELETE FROM attachments WHERE id=?", k)
		}
	}
}
func (h *helpRequest) messageFiles() []M {
	out := []M{}
	ids := arr(h.data, "attachments")
	check(len(ids) <= 5, 413, "每条最多 5 件")
	seen := map[string]bool{}
	var total int64
	for _, x := range ids {
		fid, ok := x.(string)
		check(ok && !seen[fid], 422, "附件编号重复或无效")
		seen[fid] = true
		var name, hash string
		var n int64
		check(h.tx.QueryRow("SELECT name,size,sha FROM attachments WHERE id=? AND chat=? AND device=? AND message='' AND sha<>''", fid, h.chat.Public["conversation_id"], h.ID).Scan(&name, &n, &hash) == nil, 422, "附件未就绪，请重试")
		total += n
		check(total <= 50*MiB, 413, "单条合计超过 50 MiB")
		st, e := os.Stat(h.filePath(fid))
		check(e == nil && st.Size() == n, 422, "附件内容不完整")
		out = append(out, M{"attachment_id": fid, "original_name": name, "size_bytes": n, "sha256": hash, "state": "ready"})
	}
	return out
}
func (h *helpRequest) checkFile(fid string) {
	var hash string
	var n int64
	check(h.tx.QueryRow("SELECT size,sha FROM attachments WHERE id=? AND chat=? AND message<>''", fid, h.chat.Public["conversation_id"]).Scan(&n, &hash) == nil, 422, "无对应附件")
	f, e := os.Open(h.filePath(fid))
	check(e == nil, 422, "证据附件缺失")
	defer f.Close()
	sum := sha256.New()
	size, e := io.Copy(sum, f)
	check(e == nil && size == n && fmt.Sprintf("%x", sum.Sum(nil)) == hash, 422, "证据摘要不符")
}
func chatType(ext string, data []byte) bool {
	if len(data) < 1 || bytes.HasPrefix(data, []byte("MZ")) || bytes.HasPrefix(data, []byte("\x7fELF")) || bytes.HasPrefix(data, []byte("#!")) {
		return false
	}
	switch ext {
	case ".dwg":
		return bytes.HasPrefix(data, []byte("AC10"))
	case ".dxf":
		return bytes.Contains(data, []byte("SECTION")) || bytes.HasPrefix(data, []byte("AutoCAD Binary DXF"))
	case ".txt":
		return utf8.Valid(data) && !bytes.Contains(data, []byte{0}) && strings.HasPrefix(http.DetectContentType(data), "text/plain")
	case ".zip", ".docx", ".xlsx", ".pptx":
		return bytes.HasPrefix(data, []byte("PK\x03\x04"))
	default:
		return http.DetectContentType(data) == map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp", ".pdf": "application/pdf"}[ext]
	}
}
func (h *helpRequest) upload(op, k string) M {
	in := h.data
	cid := h.chat.Public["conversation_id"]
	var name, hash string
	var n int64
	if op == "attach" {
		name = str(in, "original_name")
		n = int64(num(in, "size_bytes"))
		client := str(in, "client_id")
		check(refPattern.MatchString(client) && n > 0 && n <= 20*MiB, 413, "每件最多 20 MiB，不支持空文件")
		check(validName(name) && strings.Contains(" .jpg .jpeg .png .webp .pdf .docx .xlsx .pptx .zip .txt .dwg .dxf ", " "+strings.ToLower(filepath.Ext(name))+" "), 415, "聊天不支持这个文件名或格式")
		var oldName string
		var oldSize int64
		if h.tx.QueryRow("SELECT id,name,size FROM attachments WHERE chat=? AND device=? AND client=?", cid, h.ID, client).Scan(&k, &oldName, &oldSize) != nil {
			check(h.app.allow(h.r, "chat-files", 25), 429, "请稍后继续上传")
			var used int64
			must(h.tx.QueryRow("SELECT coalesce(sum(size),0) FROM attachments").Scan(&used))
			check(used+n <= h.cfg.QuotaMiB*MiB && h.spare(n), 507, "客服附件空间不足，请先发文字")
			k = id("att_")
			execSQL(h.tx, "INSERT INTO attachments(id,chat,device,client,name,size,stamp) VALUES(?,?,?,?,?,?,?)", k, cid, h.ID, client, name, n, time.Now().Unix())
		} else {
			check(oldName == name && oldSize == n, 409, "附件标识已被使用")
		}
	}
	check(h.tx.QueryRow("SELECT name,size,sha FROM attachments WHERE id=? AND chat=? AND device=? AND message=''", k, cid, h.ID).Scan(&name, &n, &hash) == nil, 410, "附件不可用，请重新选择")
	path := h.filePath(k)
	if op == "cancel" {
		e := os.Remove(path)
		if e != nil && !os.IsNotExist(e) {
			must(e)
		}
		execSQL(h.tx, "DELETE FROM attachments WHERE id=?", k)
		return M{"ok": true}
	}
	var off int64
	if st, e := os.Stat(path); e == nil {
		off = st.Size()
	} else if !os.IsNotExist(e) {
		must(e)
	}
	if op == "part" {
		check(hash == "" && len(h.raw) > 0 && off+int64(len(h.raw)) <= n && seq(h.r.URL.Query().Get("offset")) == off, 409, "上传位置变化，请重试")
		check(h.spare(int64(len(h.raw))), 507, "磁盘不足")
		f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		must(e)
		defer f.Close()
		_, e = f.Write(h.raw)
		if e == nil {
			e = f.Sync()
		}
		check(e == nil, 507, "分片写入失败")
		off += int64(len(h.raw))
	}
	if op == "finish" {
		check(off == n, 409, "附件未上传完整")
		b, e := os.ReadFile(path)
		must(e)
		check(int64(len(b)) == n && chatType(strings.ToLower(filepath.Ext(name)), b), 415, "附件内容与类型不符，请移除后重选")
		hash = digest(b)
		check(in["sha256"] == hash, 422, "校验失败，请移除后重选")
	}
	execSQL(h.tx, "UPDATE attachments SET stamp=?,sha=? WHERE id=?", time.Now().Unix(), hash, k)
	return M{"attachment_id": k, "offset": off, "sha256": hash}
}
func (h *helpRequest) spare(n int64) bool {
	a := h.app
	var inbox int64
	must(a.db.QueryRow("SELECT coalesce(sum(size),0) FROM files WHERE sub<>'' AND state='available'").Scan(&inbox))
	floor := a.ReserveMiB*MiB + max(int64(0), a.QuotaMiB*MiB-inbox)
	if a.center != nil {
		floor += a.Delivery.QuotaMiB * MiB
	}
	return freeBytes(h.dir) >= floor+n
}
func (h *helpRequest) download(k string) {
	var name, hash string
	var size int64
	check(h.tx.QueryRow("SELECT name,sha,size FROM attachments WHERE id=? AND chat=? AND message<>'' AND sha<>''", k, h.chat.Public["conversation_id"]).Scan(&name, &hash, &size) == nil, 404, "附件不可用")
	if r := h.r.Header.Get("Range"); r != "" {
		bounds, ok := strings.CutPrefix(r, "bytes=")
		first, last, split := strings.Cut(bounds, "-")
		start, e := strconv.ParseUint(first, 10, 63)
		end, ee := strconv.ParseUint(last, 10, 63)
		check(ok && split && e == nil && start < uint64(size) && (last == "" || ee == nil && end >= start), 416, "请使用有效的单段续传范围")
	}
	select {
	case h.transfer <- struct{}{}:
		defer func() { <-h.transfer }()
	default:
		panic(fault{429, "下载繁忙"})
	}
	f, e := os.Open(h.filePath(k))
	check(e == nil, 404, "附件缺失，请人工核实")
	defer f.Close()
	st, e := f.Stat()
	check(e == nil && st.Size() == size, 422, "附件不完整")
	h.record("download", k)
	must(h.tx.Commit())
	w := h.w
	w.Header().Set("ETag", strconv.Quote(hash))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	meter := &meter{ResponseWriter: w, status: 200}
	http.ServeContent(meter, h.r, "", st.ModTime(), f)
	h.db.Exec("INSERT INTO downloads VALUES(?,?) ON CONFLICT(shop) DO UPDATE SET n=n+excluded.n", h.Shop, meter.bytes)
}

// Adapt the existing receipt writer without sending another HTTP request.
type supportReceipt struct {
	bytes.Buffer
	status  int
	headers http.Header
}

func (w *supportReceipt) Header() http.Header    { return w.headers }
func (w *supportReceipt) WriteHeader(status int) { w.status = status }
func (h *helpRequest) supplement() M {
	v := h.chat.Public
	in := h.data
	cid := str(v, "conversation_id")
	check(v["binding"] == "verified" && v["order_key"] != nil && num(in, "binding_revision") == num(v, "binding_revision"), 403, "请先核实订单归属")
	check(in["confirmed"] == true && nonempty(str(in, "requirements"), 10000), 400, "请确认本次补交内容")
	selected := arr(in, "sources")
	check(len(selected) > 0 && len(selected) <= 20, 400, "请选择 1 至 20 条客户原话")
	client := str(in, "client_id")
	check(refPattern.MatchString(client), 400, "请提供操作编号")
	return h.once("supplement", client, func() M {
		a := h.app
		var entry string
		check(a.db.QueryRow("SELECT token FROM shops WHERE id=? AND active=1", h.Shop).Scan(&entry) == nil, 409, "该店暂时停止收件")
		sub := submission{Number: str(v, "order_no"), Batch: str(in, "batch"), Requirements: str(in, "requirements"), Nonce: digest([]byte(cid + "/" + client))}
		check(digits.MatchString(sub.Batch) && seqBatch(sub.Batch) > 0, 400, "请核对批次")
		copied := []string{}
		sources := []M{}
		var provenance strings.Builder
		var total int64
		seen := map[string]bool{}
		for _, item := range selected {
			row, ok := item.(M)
			check(ok, 400, "来源无效")
			mid := str(row, "message_id")
			m := unpack(one(h.tx, "SELECT doc FROM messages WHERE chat=? AND id=? AND sender='customer'", cid, mid))
			purpose := str(row, "purpose")
			replace := str(row, "replace")
			check(purpose == "追加" || purpose == "参考" || purpose == "替换" && nonempty(replace, 160), 422, "替换时请写明原文件")
			src := M{"message_id": mid, "received_at": m["received_at"], "purpose": purpose, "replace": replace, "attachment_id": row["attachment_id"]}
			fmt.Fprintf(&provenance, "\n[%s %s %s] ", mid, m["received_at"], purpose)
			if purpose == "替换" {
				fmt.Fprintf(&provenance, "原件 %s → ", replace)
			}
			if fid := str(row, "attachment_id"); fid != "" {
				var n int64
				var sha, name string
				check(!seen[fid] && h.tx.QueryRow("SELECT name,size,sha FROM attachments WHERE chat=? AND message=? AND id=?", cid, mid, fid).Scan(&name, &n, &sha) == nil, 422, "附件与消息不匹配")
				seen[fid] = true
				total += n
				check(n <= a.FileMiB*MiB && total <= a.TotalMiB*MiB && int64(len(copied)) < a.Count, 413, "正式收件超限")
				h.checkFile(fid)
				copied = append(copied, fid)
				src["sha256"] = sha
				src["original_name"] = name
				provenance.WriteString(name)
			} else {
				provenance.WriteString(str(m, "text"))
			}
			sources = append(sources, src)
		}
		sub.Requirements += "\n\n客户确认的补交来源（原始留言时间）" + provenance.String()
		check(utf8.RuneCountInString(sub.Requirements) <= 10000, 413, "含来源记录超过 10000 字，请减少选择或分批提交")
		// A committed inbox row is authoritative after a crash between databases.
		fingerprint := digest(encode(in))
		h.prepareLink(sub.Nonce, M{"chat": cid, "shop": h.Shop, "binding": v["binding_revision"], "client": client, "hash": fingerprint, "sources": sources, "count": len(copied)})
		var sid, stamp, batch string
		err := a.db.QueryRow("SELECT id,stamp,batch FROM subs WHERE shop=? AND nonce=?", h.Shop, sub.Nonce).Scan(&sid, &stamp, &batch)
		if err == sql.ErrNoRows {
			h.stageFormal(&sub, copied, entry, total)
			result := &supportReceipt{headers: http.Header{}}
			a.commitSubmission(result, sub, entry, h.Shop)
			doc := unpack(result.Bytes())
			check(result.status == 200, result.status, str(obj(doc, "error"), "message"))
			sid = str(doc, "submission_id")
			stamp = str(doc, "submitted_at")
			batch = str(doc, "batch")
		} else {
			must(err)
		}
		result := M{"submission_id": sid, "submitted_at": stamp, "order_no": sub.Number, "batch": batch, "file_count": len(copied)}
		h.linkReceipt(sid, sources)
		return result
	})
}
func (h *helpRequest) linkReceipt(sid string, sources any) {
	v := h.chat.Public
	execSQL(h.tx, "INSERT INTO links VALUES(?,?,?)", sid, v["conversation_id"], encode(sources))
	h.record("supplement", M{"submission_id": sid, "sources": sources})
	v["submission_ids"] = append(arr(v, "submission_ids"), sid)
	h.chat.NeedsReview = true
	h.bump("conversation.changed")
	h.event("submission.linked", sid, num(v, "revision"))
}

// The journal precedes the inbox commit. Only a later sweep observing both
// committed rows may remove it. The support transaction serializes writers.
func (h *helpRequest) prepareLink(nonce string, j M) {
	path := filepath.Join(h.dir, "pending", nonce)
	if b, err := os.ReadFile(path); err == nil {
		check(unpack(b)["hash"] == j["hash"], 409, "本次补件编号已被使用")
		return
	} else if !os.IsNotExist(err) {
		must(err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".stage-")
	must(err)
	defer os.Remove(f.Name())
	_, err = f.Write(encode(j))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	must(err)
	must(closeErr)
	must(os.Rename(f.Name(), path))
}
func (h *helpRequest) reconcile() {
	dir := filepath.Join(h.dir, "pending")
	list, err := os.ReadDir(dir)
	must(err)
	for _, file := range list {
		nonce := file.Name()
		path := filepath.Join(dir, nonce)
		if !noncePattern.MatchString(nonce) {
			continue
		}
		b, err := os.ReadFile(path)
		must(err)
		j := unpack(b)
		var sid, stamp, batch, no string
		err = h.app.db.QueryRow("SELECT id,stamp,batch,number FROM subs WHERE shop=? AND nonce=?", j["shop"], nonce).Scan(&sid, &stamp, &batch, &no)
		if err == sql.ErrNoRows {
			if info, e := file.Info(); e == nil && time.Since(info.ModTime()) > 24*time.Hour {
				os.Remove(path)
			}
			continue
		}
		must(err)
		var n int
		must(h.tx.QueryRow("SELECT count(*) FROM links WHERE sub=?", sid).Scan(&n))
		if n > 0 {
			os.Remove(path)
			continue
		}
		h.load(str(j, "chat"))
		v := h.chat.Public
		if h.Shop != j["shop"] || num(v, "binding_revision") != num(j, "binding") || v["order_no"] != no {
			h.record("supplement_needs_review", sid)
			h.chat.NeedsReview = true
			execSQL(h.tx, "INSERT INTO links VALUES(?,?,?)", sid, j["chat"], encode(j["sources"]))
			h.bump("conversation.changed")
		} else {
			h.linkReceipt(sid, j["sources"])
			result := M{"submission_id": sid, "submitted_at": stamp, "order_no": no, "batch": batch, "file_count": j["count"]}
			execSQL(h.tx, "INSERT INTO operations VALUES(?,?,?,?,?)", j["chat"], "supplement", j["client"], j["hash"], encode(result))
		}
		h.save()
	}
}
func seqBatch(s string) int { n, _ := strconv.Atoi(s); return n }
func (h *helpRequest) stageFormal(sub *submission, ids []string, entry string, total int64) {
	a := h.app
	a.write.Lock()
	defer a.write.Unlock()
	used, free, e := a.capacity()
	must(e)
	check(used+total <= a.QuotaMiB*MiB && free >= a.ReserveMiB*MiB+total, 507, "正式收件空间不足")
	for _, fid := range ids {
		var n int64
		var name, sha string
		must(h.tx.QueryRow("SELECT name,size,sha FROM attachments WHERE id=?", fid).Scan(&name, &n, &sha))
		k := id("file_")
		_, e = a.db.Exec("INSERT INTO files(id,entry,name,size,touched) VALUES(?,?,?,?,?)", k, entry, name, n, time.Now().Unix())
		must(e)
		src, e := os.Open(h.filePath(fid))
		must(e)
		defer src.Close()
		dest, e := os.OpenFile(a.object(k), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		must(e)
		hash := sha256.New()
		written, e := io.Copy(io.MultiWriter(dest, hash), src)
		se := dest.Sync()
		ce := dest.Close()
		check(written == n && e == nil && se == nil && ce == nil && fmt.Sprintf("%x", hash.Sum(nil)) == sha, 507, "正式附件保存失败")
		_, e = a.db.Exec("UPDATE files SET hash=? WHERE id=?", sha, k)
		must(e)
		sub.Files = append(sub.Files, k)
	}
}
