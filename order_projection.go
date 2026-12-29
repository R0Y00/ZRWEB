package main

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Only a verified chat supplies an order identity. Visitor hints, typed order
// numbers in messages, filenames and inbox submissions are never join keys.
func (h *helpRequest) linkNumber(v M) string {
	if v["binding"] != "verified" || v["test"] != h.test {
		return ""
	}
	shop := str(v, "shop_id")
	n := strings.ToUpper(strings.TrimSpace(str(v, "order_no")))
	if deskNumber(shop, n) && orderKey(shop, n) == v["order_key"] {
		return n
	}
	if alias := str(v, "legacy_ref"); alias != "" {
		var resolved string
		err := h.tx.QueryRow("SELECT number FROM od_alias WHERE shop=? AND alias=? AND chat=? AND binding=?", shop, alias, v["conversation_id"], v["binding_revision"]).Scan(&resolved)
		if err != sql.ErrNoRows {
			must(err)
		}
		return resolved
	}
	return ""
}

type deskID struct{ shop, number string }

// The triggers only enqueue ids. Existing chat writes never depend on the
// order projection, even during rollback to a binary unaware of these tables.
func (h *helpRequest) refreshDesk() {
	affected := map[deskID]bool{}
	for {
		rows := rowsOf(h.tx, "SELECT chat FROM od_dirty LIMIT 200")
		ids := []string{}
		for rows.Next() {
			var id string
			must(rows.Scan(&id))
			ids = append(ids, id)
		}
		must(rows.Err())
		rows.Close()
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			var old deskID
			err := h.tx.QueryRow("SELECT shop,number FROM od_links WHERE chat=?", id).Scan(&old.shop, &old.number)
			if err != sql.ErrNoRows {
				must(err)
				if old.number != "" {
					affected[old] = true
				}
			}
			var d dialogue
			must(json.Unmarshal(one(h.tx, "SELECT doc FROM chats WHERE id=?", id), &d))
			v := d.Public
			n, shop := h.linkNumber(v), str(v, "shop_id")
			if n != "" {
				for _, sid := range arr(v, "submission_ids") {
					var found bool
					must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_receipts WHERE chat=? AND sub=?)", id, sid).Scan(&found))
					if found {
						continue
					}
					var at, batch string
					err := h.app.db.QueryRow("SELECT stamp,batch FROM subs WHERE shop=? AND id=? AND okey=?", shop, sid, orderKey(shop, n)).Scan(&at, &batch)
					if err == nil {
						execSQL(h.tx, "INSERT INTO od_receipts VALUES(?,?,?,?)", id, sid, at, batch)
					} else if err != sql.ErrNoRows {
						must(err)
					}
				}
			}
			var stamp string
			must(h.tx.QueryRow(`SELECT coalesce((SELECT stamp FROM feed WHERE chat=? AND type IN ('message.created','case.changed','submission.linked') ORDER BY stamp DESC,seq DESC LIMIT 1),
   (SELECT stamp FROM feed WHERE chat=? ORDER BY seq LIMIT 1),'')`, id, id).Scan(&stamp))
			execSQL(h.tx, "INSERT OR REPLACE INTO od_links VALUES(?,?,?,?,?,?,?)", id, shop, n, num(v, "binding_revision"), str(v, "unit"), stamp, v["binding"] != "frozen" && v["test"] == h.test)
			if n != "" {
				if obj(v, "context") != nil {
					execSQL(h.tx, "INSERT OR IGNORE INTO od_orders(shop,number) VALUES(?,?)", shop, n)
				}
				affected[deskID{shop, n}] = true
			}
			execSQL(h.tx, "DELETE FROM od_dirty WHERE chat=?", id)
		}
	}
	for key := range affected {
		h.updateOrder(key.shop, key.number)
	}
}

type deskStage struct {
	Unit     string `json:"unit_id"`
	Version  string `json:"version_id"`
	Part     string `json:"part_id"`
	Started  string `json:"started"`
	Progress string `json:"progress"`
	Verified string `json:"verified"`
	Packed   string `json:"packed"`
	Returned string `json:"owner_returned"`
	Sent     string `json:"sent_confirmed"`
	Held     bool   `json:"held"`
	Closed   bool   `json:"closed"`
	Current  bool   `json:"current"`
	first    int
}

type deskState struct {
	Stages                 []*deskStage `json:"stages"`
	Rounds                 int          `json:"rounds"`
	Returned               string       `json:"last_return"`
	Synced                 string       `json:"last_sync"`
	Revision               int          `json:"revision"`
	stamp, kind, progress  string
	active, verify, closed bool
}

func (h *helpRequest) deskState(shop, n string) deskState {
	rows := rowsOf(h.tx, "SELECT unit,version,part,kind,happened,recorded,revision FROM od_events WHERE shop=? AND number=? ORDER BY happened,seq", shop, n)
	defer rows.Close()
	state := deskState{Stages: []*deskStage{}}
	byID := map[[3]string]*deskStage{}
	latest := map[string]*deskStage{}
	versions := map[[2]string]bool{}
	for rows.Next() {
		var unit, version, part, kind, at, stamp string
		var rev int
		must(rows.Scan(&unit, &version, &part, &kind, &at, &stamp, &rev))
		state.stamp, state.kind = at, kind
		if rev > state.Revision {
			state.Synced = stamp
			state.Revision = rev
		}
		key := [3]string{unit, version, part}
		stage := byID[key]
		if stage == nil {
			stage = &deskStage{Unit: unit, Version: version, Part: part, Started: at, first: rev}
			byID[key] = stage
			state.Stages = append(state.Stages, stage)
			// A new part for an older version cannot supersede a newer set.
			vkey := [2]string{unit, version}
			if latest[unit] == nil || latest[unit].Version == version || (version != "" && !versions[vkey]) {
				latest[unit] = stage
			}
			versions[vkey] = true
		}
		stage.Closed = kind == "closed"
		switch kind {
		case "verified":
			stage.Verified = at
		case "packed":
			stage.Packed = at
		case "owner_returned":
			stage.Returned = at
			state.Returned = at
		case "sent_confirmed":
			stage.Sent = at
		case "aftercare":
			state.Rounds++
		case "closed":
		default:
			stage.Progress = kind
			stage.Held = kind == "held"
		}
	}
	must(rows.Err())
	sort.Slice(state.Stages, func(i, j int) bool {
		a, b := state.Stages[i], state.Stages[j]
		if a.Started != b.Started {
			return a.Started > b.Started
		}
		return a.first > b.first
	})
	state.closed = len(state.Stages) > 0
	for _, stage := range state.Stages {
		if latest[stage.Unit] != stage {
			continue
		}
		stage.Current = true
		state.closed = state.closed && stage.Closed
		state.active = state.active || (!stage.Closed && stage.Returned == "" && stage.Sent == "")
		state.verify = state.verify || stage.Held || (!stage.Closed && stage.Returned != "" && stage.Sent == "")
		if state.progress == "" {
			switch {
			case stage.Held:
				state.progress = "held"
			case stage.Closed:
				state.progress = "closed"
			case stage.Sent != "":
				state.progress = "sent_confirmed"
			case stage.Returned != "":
				state.progress = "owner_returned"
			case stage.Packed != "":
				state.progress = "packed"
			case stage.Verified != "":
				state.progress = "verified"
			default:
				state.progress = stage.Progress
			}
		}
	}
	return state
}

func (h *helpRequest) orderChats(shop, n string) []*dialogue {
	rows := rowsOf(h.tx, `SELECT c.doc FROM od_links l JOIN chats c ON c.id=l.chat AND c.shop=l.shop
 WHERE l.shop=? AND l.number=? ORDER BY l.stamp DESC,l.chat`, shop, n)
	defer rows.Close()
	ds := []*dialogue{}
	for rows.Next() {
		var b []byte
		must(rows.Scan(&b))
		var d dialogue
		must(json.Unmarshal(b, &d))
		ds = append(ds, &d)
	}
	must(rows.Err())
	return ds
}

func (h *helpRequest) updateOrder(shop, n string) {
	var exists bool
	must(h.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM od_orders WHERE shop=? AND number=?)", shop, n).Scan(&exists))
	if !exists {
		return
	}
	state := h.deskState(shop, n)
	stamp, kind, progress := state.stamp, state.kind, state.progress
	unread, open, cases := 0, 0, 0
	follow, request, changed := false, false, false
	preview := ""
	chats := h.orderChats(shop, n)
	for _, d := range chats {
		v := d.Public
		cid := str(v, "conversation_id")
		unread += d.Unread
		follow = follow || d.PendingSince != "" || d.Requested || d.NeedsReview || d.Urgent
		request = request || d.Requested
		changed = changed || d.NeedsReview
		for _, id := range arr(v, "case_ids") {
			cases++
			ticket := unpack(one(h.tx, "SELECT doc FROM tickets WHERE chat=? AND id=? ORDER BY rev DESC LIMIT 1", cid, id))
			if ticket["state"] != "closed" {
				open++
			}
		}
		ctx := obj(v, "context")
		if progress == "" {
			progress = str(ctx, "progress")
		}
		// Legacy projections are historical hints, never counted as new rounds.
		if state.Revision == 0 {
			for _, key := range []string{"first_started_at", "last_handover_at"} {
				if t, e := time.Parse(time.RFC3339, str(ctx, key)); e == nil && t.In(zone).Format(time.RFC3339) > stamp {
					stamp = t.In(zone).Format(time.RFC3339)
					kind = key
					preview = ""
				}
			}
		}
		var action, at, object string
		err := h.tx.QueryRow(`SELECT type,coalesce(r.stamp,f.stamp) AS activity,object FROM feed f LEFT JOIN od_receipts r ON r.chat=f.chat AND r.sub=f.object
 WHERE f.chat=? AND type IN ('message.created','case.changed','submission.linked') ORDER BY activity DESC,f.seq DESC LIMIT 1`, cid).Scan(&action, &at, &object)
		if err == sql.ErrNoRows {
			continue
		}
		must(err)
		if at > stamp || at == stamp && preview == "" {
			stamp, kind, preview = at, action, ""
			if kind == "message.created" {
				m := unpack(one(h.tx, "SELECT doc FROM messages WHERE id=? AND chat=?", object, cid))
				text := []rune(strings.TrimSpace(str(m, "text")))
				preview = string(text[:min(88, len(text))])
				if preview == "" {
					preview = "附件"
				}
			}
		}
	}
	summary := M{"progress": progress, "kind": kind, "preview": preview, "open": open, "requested": request, "changed": changed, "chats": len(chats), "revision": state.Revision}
	execSQL(h.tx, `UPDATE od_orders SET stamp=?,follow=?,active=?,care=?,verify=?,closed=?,unread=?,summary=? WHERE shop=? AND number=?`,
		stamp, follow, state.active, cases > 0 || request || state.Rounds > 0, state.verify, state.closed, unread, encode(summary), shop, n)
}
