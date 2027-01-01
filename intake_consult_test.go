package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// A copied shop link must land on that shop's form before the browser derives
// either the upload URL or the consultation entry from location.pathname.
func TestIntakeAndConsultationTogether(t *testing.T) {
	a := newDeskFixture(t, true)
	call := func(method, path, accept string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://desk.invalid/s/"+path, nil)
		r.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	for _, shop := range []string{"main", "branch02"} {
		var token string
		if err := a.db.QueryRow("SELECT token FROM shops WHERE id=?", shop).Scan(&token); err != nil {
			t.Fatal(err)
		}
		copied := strings.ToUpper(token[:12]) + "%20%E2%80%8B" + token[12:] + "%E3%80%82"
		w := call("GET", copied, "text/html")
		if w.Code != 302 || w.Header().Get("Location") != "/s/"+token {
			t.Fatal(shop, "copied link")
		}
		w = call("GET", token, "text/html")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "id=\"ask\"") {
			t.Fatal(shop, "consultation unavailable")
		}
		w = call("GET", token+"/info", "application/json")
		var info M
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil || info["shop_id"] != shop || info["support"] != true {
			t.Fatal(shop, "form metadata")
		}
		if s, _, cookie := consultCall(a, "start", M{"entry": token, "order_no": "000123"}, nil); s != 200 || cookie == nil {
			t.Fatal(shop, "order consultation")
		}
		if w = call("GET", copied+"/info", "application/json"); w.Code != 404 {
			t.Fatal("noncanonical API path")
		}
		if w = call("POST", copied+"/submit", "application/json"); w.Code != 404 {
			t.Fatal("noncanonical POST")
		}
		if _, err := a.db.Exec("UPDATE shops SET active=0 WHERE id=?", shop); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{token, token[:31], copied} {
			w = call("GET", path, "text/html")
			id := w.Header().Get("X-Request-ID")
			body := w.Body.String()
			if w.Code != 404 || id == "" || !strings.Contains(body, id) || !strings.Contains(body, "收件页暂时打不开") || strings.Contains(body, token) || strings.Contains(body, "paused") {
				t.Fatal(shop, "invalid mobile error page")
			}
			w = call("GET", path, "application/json")
			if w.Code != 404 || !json.Valid(w.Body.Bytes()) {
				t.Fatal(shop, "error response must stay JSON")
			}
		}
	}
}
