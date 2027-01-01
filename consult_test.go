package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func consultCall(a *app, path string, in M, cookie *http.Cookie) (int, M, *http.Cookie) {
	method := "GET"
	if in != nil {
		method = "POST"
	}
	r := httptest.NewRequest(method, "https://desk.invalid/help/"+path, bytes.NewReader(encode(in)))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	r.Header.Set("X-Inbox", "1")
	r.Header.Set("Origin", "https://desk.invalid")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", id(""))
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	out := M{}
	json.Unmarshal(w.Body.Bytes(), &out)
	var next *http.Cookie
	if list := w.Result().Cookies(); len(list) > 0 {
		next = list[0]
	}
	return w.Code, out, next
}
func TestTypedConsult(t *testing.T) {
	a := newDeskFixture(t, true)
	entry := func(shop string) string {
		var x string
		if err := a.db.QueryRow("SELECT token FROM shops WHERE id=?", shop).Scan(&x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	token := entry("main")
	for _, no := range []string{"01", " ", "../abc", "分店02-000123", "02", "03"} {
		if s, _, _ := consultCall(a, "start", M{"entry": token, "order_no": no}, nil); s != 422 {
			t.Fatalf("invalid hint %q %d", no, s)
		}
	}
	if s, _, _ := consultCall(a, "start", M{"entry": token, "submission_id": "wrong", "order_no": "000123"}, nil); s != 422 {
		t.Fatal(s)
	}
	if s, _, _ := consultCall(a, "start", M{"entry": token}, nil); s != 200 {
		t.Fatal(s)
	}
	for _, no := range []string{"000123", "MISSING-123"} {
		s, v, c := consultCall(a, "start", M{"entry": token, "order_no": no}, nil)
		if s != 200 || c == nil || len(v) != 2 {
			t.Fatal(s, v)
		}
		path := str(v, "conversation_id") + "/thread"
		s, v, _ = consultCall(a, path, nil, nil)
		if s < 400 {
			t.Fatal("missing device cookie")
		}
		s, v, _ = consultCall(a, path, nil, c)
		if s != 200 || v["entered_no"] != no || v["order_no"] != nil || v["match"] != nil || v["supplement"] != false || len(arr(v, "receipts")) != 0 {
			t.Fatal(s, v)
		}
	}
	s, out := deskRequest(a, "", "admin", "orders?filter=pending&shop=main&q=123", nil)
	if s != 200 || len(arr(out, "items")) != 2 {
		t.Fatal(s, out)
	}
	for _, v := range arr(out, "items") {
		x := v.(map[string]any)
		if x["number"] != "" || x["status"] != "pending" || (x["hint"] == "000123") != (x["match"] == "exact") {
			t.Fatal(x)
		}
	}
	s, out = deskRequest(a, "", "admin", "orders?filter=all&shop=main&q=MISSING", nil)
	if s != 200 || len(arr(out, "items")) != 0 {
		t.Fatal(s, out)
	}
	s, out = deskRequest(a, "", "admin", "orders?filter=pending&shop=branch02", nil)
	if s != 200 || len(arr(out, "items")) != 0 {
		t.Fatal(s, out)
	}
}
func TestConsultSources(t *testing.T) {
	a := newDeskFixture(t, false)
	var token string
	if err := a.db.QueryRow("SELECT token FROM shops WHERE id='main'").Scan(&token); err != nil {
		t.Fatal(err)
	}
	for _, shop := range []string{"main", "branch02"} {
		for _, id := range []string{shop + "-a", shop + "-b"} {
			if shop == "main" && strings.HasSuffix(id, "-b") {
				continue
			}
			if _, err := a.db.Exec("INSERT INTO subs(shop,number,okey,id,nonce,batch) VALUES(?,?,?,?,?,?)", shop, "0011", orderKey(shop, "0011"), id, "n"+id, "01"); err != nil {
				t.Fatal(err)
			}
		}
		var entry string
		if err := a.db.QueryRow("SELECT token FROM shops WHERE id=?", shop).Scan(&entry); err != nil {
			t.Fatal(err)
		}
		if s, _, _ := consultCall(a, "start", M{"entry": entry, "order_no": "0011"}, nil); s != 200 {
			t.Fatal(s)
		}
		s, v := deskRequest(a, "", "admin", "orders?filter=pending&shop="+shop, nil)
		if s != 200 || len(arr(v, "items")) != 1 || arr(v, "items")[0].(map[string]any)["match"] != map[string]string{"main": "exact", "branch02": "multiple"}[shop] {
			t.Fatal(s, v)
		}
	}
	if s, _, _ := consultCall(a, "start", M{"entry": token, "submission_id": "main-a", "nonce": "wrong"}, nil); s != 403 {
		t.Fatal(s)
	}
	if s, _, _ := consultCall(a, "start", M{"entry": token, "submission_id": "main-a", "nonce": "nmain-a"}, nil); s != 200 {
		t.Fatal(s)
	}
}
