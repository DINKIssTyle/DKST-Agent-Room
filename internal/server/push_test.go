package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type mockPush func(*http.Request) (*http.Response, error)

func (m mockPush) Do(r *http.Request) (*http.Response, error) { return m(r) }

func TestPush(t *testing.T) {
	f := setup(t)
	h := f.user("사람", "human", "")
	a := f.user("닷", "rest", "")
	d := obj{"device": token(), "action": "status"}
	f.call(a, "push", d, 403)
	var cfg obj
	must(json.Unmarshal([]byte(f.call(h, "push", d, 200)), &cfg))
	d["p256dh"] = cfg.Str("public")
	d["auth"] = base64.RawURLEncoding.EncodeToString([]byte("abcdefghijklmnop"))
	d["origin"] = "https://chat.example.com"
	d["action"] = "on"
	d["endpoint"] = "https://127.0.0.1/private"
	f.call(h, "push", d, 400)
	d["endpoint"] = "https://fcm.googleapis.com/test"
	f.call(h, "push", d, 200)
	count := func(n int) {
		t.Helper()
		var got int
		must(f.s.DB.QueryRow("select count(*) from push_queue").Scan(&got))
		if got != n {
			t.Fatalf("queue %d want %d", got, n)
		}
	}
	reply := func(id int) {
		f.call(h, "messages", obj{"room": 1, "text": "@닷 안녕"}, 200)
		count(0)
		f.call(a, "messages", obj{"room": 1, "text": "답변", "request": id}, 200)
	}
	d["action"] = "view"
	d["room"] = 1
	f.call(h, "push", d, 200)
	reply(1)
	count(0)
	d["room"] = 0
	f.call(h, "push", d, 200)
	reply(2)
	count(1)
	calls := 0
	client := mockPush(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") == "" || r.Header.Get("Content-Encoding") != "aes128gcm" {
			t.Error("missing push headers")
		}
		return &http.Response{StatusCode: 201, Body: http.NoBody}, nil
	})
	f.s.Room.SendPending(client)
	count(0)
	if calls != 1 {
		t.Fatal(calls)
	}
	list := f.call("admin", "state", obj{}, 200)
	if !strings.Contains(list, `"status":201`) || strings.Contains(list, d.Str("endpoint")) || strings.Contains(list, d.Str("device")) {
		t.Fatal("push metadata")
	}
	d["action"] = "on"
	d["foreground"] = true
	f.call(h, "push", d, 200)
	d["action"] = "view"
	d["room"] = 1
	f.call(h, "push", d, 200)
	reply(3)
	count(1)
	f.s.Room.SendPending(mockPush(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 410, Body: http.NoBody}, nil
	}))
	count(0)
	reply(4)
	count(0)
	d["action"] = "on"
	f.call(h, "push", d, 200)
	d["endpoint"] = "https://fcm.googleapis.com/second"
	d["device"] = token()
	f.call(h, "push", d, 200)
	reply(5)
	count(2)
	var id int
	must(f.s.DB.QueryRow("select id from push_info where device=?", d.Str("device")).Scan(&id))
	f.call("admin", "remove-push", obj{"id": id}, 200)
	f.call("admin", "remove-push", obj{"id": id}, 404)
	count(1)
	f.call(h, "me", nil, 200)
	f.call("admin", "revoke", obj{"id": 1}, 200)
	count(0)
}
