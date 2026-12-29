package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

//go:embed client/support_examples.json
var supportFixtures []byte

// This command only creates a NEW instance. There is no HTTP seed endpoint.
func supportLab(dir string) (err error) {
	if os.Getenv("ZR_DATA") == "" || !filepath.IsAbs(dir) {
		return errors.New("set ZR_DATA to a new absolute directory")
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err = initialize(dir); err != nil {
		return err
	}
	cfg := defaults()
	cfg.Listen = "127.0.0.1:18787"
	cfg.Support.Mode = "test"
	cfg.Delivery.Mode = "test"
	cfg.QuotaMiB = 512
	cfg.Delivery.QuotaMiB = 512
	cfg.Support.QuotaMiB = 128
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "config.json"), b, 0600); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, ".support-lab"), []byte("synthetic only\n"), 0600); err != nil {
		return err
	}
	a, err := open(dir)
	if err != nil {
		return err
	}
	defer a.db.Close()
	s, err := openSupport(a)
	if err != nil {
		return err
	}
	defer s.db.Close()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	defer func() {
		if recover() != nil {
			err = errors.New("cannot prepare support lab, use another empty path")
		}
	}()
	h := &helpRequest{support: s, tx: tx, principal: principal{ID: "lab"}}
	f := unpack(supportFixtures)
	sample := obj(f, "examples")
	origin, e := time.Parse(time.RFC3339, str(obj(sample, "status_request"), "as_of"))
	must(e)
	shift := time.Now().In(zone).Truncate(time.Second).Sub(origin)
	relative := func(t string) string {
		at, e := time.Parse(time.RFC3339, t)
		must(e)
		return at.Add(shift).In(zone).Format(time.RFC3339)
	}
	for i, x := range arr(sample, "states") {
		v := x.(M)
		v["updated_at"] = relative(str(v, "updated_at"))
		delete(v, "context") // The simulator projects the current context itself.
		h.Shop = str(v, "shop_id")
		h.chat = &dialogue{Public: v, NeedsReview: true}
		cid := str(v, "conversation_id")
		for _, row := range arr(obj(sample, []string{"main_messages", "branch_messages"}[i]), "items") {
			m := row.(M)
			m["received_at"] = relative(str(m, "received_at"))
			mid := str(m, "message_id")
			n := seq(str(m, "seq"))
			h.chat.Unread++
			if h.chat.PendingSince == "" {
				h.chat.PendingSince = str(m, "received_at")
			}
			for _, entry := range arr(m, "files") {
				a := entry.(M)
				fid := str(a, "attachment_id")
				body := []byte(str(obj(f, "fixture_text_by_attachment"), fid))
				check(digest(body) == a["sha256"], 422, "fixture")
				must(os.WriteFile(h.filePath(fid), body, 0600))
				execSQL(tx, "INSERT INTO attachments VALUES(?,?,?,?,?,?,?,?,?)", fid, cid, "lab", fid, a["original_name"], len(body), a["sha256"], mid, time.Now().Unix())
			}
			execSQL(tx, "INSERT INTO messages VALUES(?,?,?,?,?,?)", mid, cid, n, "customer", mid, encode(m))
			h.event("message.created", mid, int(n)+1)
		}
		h.save()
		h.record("lab", nil)
	}
	return tx.Commit()
}
