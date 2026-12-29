package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// No listener, external calls, production configuration or copied credentials.
func newDeskFixture(t *testing.T, syncEnabled bool) *app {
	t.Helper()
	dir := t.TempDir()
	if err := initialize(dir); err != nil {
		t.Fatal(err)
	}
	a, err := open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	if syncEnabled {
		for _, shop := range []string{"main", "branch02"} {
			a.OrderDesk[shop] = deskAccess{Visible: true, Read: true, Write: true, Orders: []string{"000123", "000124"}}
		}
	}
	a.help, err = openSupport(a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.help.db.Close() })
	if !a.help.deskReady || len(a.deskShops()) != 2 {
		t.Fatal("expected both store workspaces")
	}
	a.sessions["https://desk.invalid/fake_admin"] = time.Now().Add(time.Hour)
	return a
}

func deskRequest(a *app, shop, role, path string, event M) (int, M) {
	method := "GET"
	if event != nil {
		method = "POST"
	}
	if role != "admin" {
		path = "/api/v1/support/order-desk/" + path
	} else {
		path = "/manage/support/order-desk/" + path
	}
	req := httptest.NewRequest(method, "https://desk.invalid"+path, bytes.NewReader(encode(event)))
	if role == "admin" {
		req.AddCookie(&http.Cookie{Name: "zr_session", Value: "fake_admin"})
		req.Header.Set("Origin", "https://desk.invalid")
		req.Header.Set("X-Inbox", "1")
	} else {
		for k, p := range a.help.keys {
			if p.Shop == shop && p.Role == role {
				req.Header.Set("Authorization", "Bearer "+k)
			}
		}
	}
	if event != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", str(event, "event_id"))
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	var result M
	if json.Unmarshal(w.Body.Bytes(), &result) != nil {
		return w.Code, nil
	}
	return w.Code, result
}

func fixtureDeskEvent(shop string, rev int, kind string) M {
	return M{"event_id": fmt.Sprintf("fixture_event_%s_%02d", shop, rev), "shop_id": shop, "order_no": "000123", "order_key": orderKey(shop, "000123"), "unit_id": "unit_a", "version_id": "v1", "part_id": "", "kind": kind, "occurred_at": fmt.Sprintf("2020-01-01T10:%02d:00+08:00", rev), "expected_revision": rev, "evidence_ref": ""}
}

func TestOrderDeskGate(t *testing.T) {
	a := newDeskFixture(t, false)
	if status, _ := deskRequest(a, "main", "read", "changes", nil); status != 404 {
		t.Fatalf("disabled: %d", status)
	}
	if status, _ := deskRequest(a, "main", "project", "events", fixtureDeskEvent("main", 0, "making")); status != 404 {
		t.Fatalf("disabled: %d", status)
	}
}

func TestOrderDeskStream(t *testing.T) {
	a := newDeskFixture(t, true)
	for rev, kind := range []string{"making", "reviewing", "verified", "packed", "owner_returned", "sent_confirmed", "aftercare", "fixing"} {
		m := fixtureDeskEvent("main", rev, kind)
		if rev >= 2 {
			m["evidence_ref"] = fmt.Sprintf("proof_%02d", rev)
		}
		if rev >= 6 {
			m["part_id"] = "rev_a"
		}
		code, receipt := deskRequest(a, "main", "project", "events", m)
		if code != 200 || num(receipt, "revision") != rev+1 {
			t.Fatalf("event %d failed: %d", rev, code)
		}
		retry, again := deskRequest(a, "main", "project", "events", m)
		if retry != 200 || !bytes.Equal(encode(receipt), encode(again)) {
			t.Fatal("replay changed")
		}
		code, detail := deskRequest(a, "main", "admin", "detail?shop=main&number=000123&view=all", nil)
		if code != 200 {
			t.Fatalf("detail: %d", code)
		}
		state := obj(detail, "state")
		stages := arr(state, "stages")
		if len(stages) == 0 {
			t.Fatal("missing stages")
		}
		current := stages[0].(M)
		if (str(current, "sent_confirmed") != "") != (rev == 5) {
			t.Fatal("sent state inferred or inherited")
		}
		if rev == 7 && num(state, "rounds") != 1 {
			t.Fatal("round counted twice")
		}
	}
	if status, _ := deskRequest(a, "branch02", "project", "events", fixtureDeskEvent("branch02", 0, "making")); status != 200 {
		t.Fatalf("second shop: %d", status)
	}
	code, page := deskRequest(a, "main", "read", "changes?limit=3", nil)
	if code != 200 || len(arr(page, "items")) != 3 || page["has_more"] != true {
		t.Fatal("first page")
	}
	cursor := str(page, "cursor")
	if code, _ = deskRequest(a, "branch02", "read", "changes?cursor="+cursor, nil); code != 410 {
		t.Fatal("foreign cursor")
	}
	code, page = deskRequest(a, "main", "read", "changes?cursor="+cursor, nil)
	if code != 200 || len(arr(page, "items")) != 5 || page["has_more"] != false {
		t.Fatal("second page")
	}
	code, data := deskRequest(a, "main", "admin", "orders?filter=all", nil)
	if code != 200 || len(arr(data, "items")) != 4 {
		t.Fatal("order index")
	}
}

func TestOrderDeskGuards(t *testing.T) {
	a := newDeskFixture(t, true)
	m := fixtureDeskEvent("main", 0, "verified")
	reject := func(shop, role string, expected int) {
		t.Helper()
		code, r := deskRequest(a, shop, role, "events", m)
		if code != expected || len(r) != 3 || r["request_id"] == nil || r["retryable"] != false {
			t.Fatalf("expected %d got %d", expected, code)
		}
	}
	reject("main", "reply", 403)
	reject("main", "read", 403)
	reject("branch02", "project", 403)
	reject("main", "project", 422)
	m["evidence_ref"] = "valid_proof"
	m["note"] = "forbidden"
	reject("main", "project", 400)
	delete(m, "note")
	m["order_key"] = "123"
	reject("main", "project", 422)
	m["order_key"] = "000123"
	m["version_id"] = ""
	reject("main", "project", 422)
	m["version_id"] = "v1"
	m["expected_revision"] = 1
	reject("main", "project", 409)
	m["expected_revision"] = 0
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, r := deskRequest(a, "main", "project", "events", m)
			if status != 200 || num(r, "revision") != 1 {
				t.Errorf("concurrent replay: %d", status)
			}
		}()
	}
	wg.Wait()
	m["kind"] = "packed"
	reject("main", "project", 409)
	m["event_id"] = "another_fixture_event"
	reject("main", "project", 409)
	m["order_no"] = "000124"
	m["order_key"] = "000124"
	reject("main", "project", 409)
	_, page := deskRequest(a, "main", "read", "changes", nil)
	if len(arr(page, "items")) != 1 {
		t.Fatal("conflicting event committed")
	}
}
