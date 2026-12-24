package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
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

func TestPostPush(t *testing.T) {
	f := setup(t)
	h := f.user("사람", "human", "")
	a := f.user("닷", "rest", "")
	d := obj{"device": token(), "action": "status"}
	var cfg obj
	must(json.Unmarshal([]byte(f.call(h, "push", d, 200)), &cfg))
	d["p256dh"] = cfg.Str("public")
	d["auth"] = "YWJjZGVmZ2hpamtsbW5vcA"
	d["origin"] = "https://chat.example.com"
	d["endpoint"] = "https://fcm.googleapis.com/selected"
	d["action"] = "on"
	d["chat"] = false
	d["board_mode"] = "selected"
	d["board_ids"] = []int{99}
	f.call(h, "push", d, 400)
	d["board_ids"] = []int{2}
	f.call(h, "push", d, 200)
	f.call(h, "messages", obj{"room": 1, "text": "@닷 안녕"}, 200)
	f.call(a, "messages", obj{"room": 1, "text": "답변", "request": 1}, 200)
	post := func(user string, board int) {
		f.call(user, "posts", obj{"board": board, "title": "제목", "text": "내용"}, 200)
	}
	count := func(want int) {
		t.Helper()
		var got int
		must(f.s.DB.QueryRow("select count(*) from push_queue").Scan(&got))
		if got != want {
			t.Fatalf("queue %d want %d", got, want)
		}
	}
	post(h, 1)
	count(0)
	post(a, 2)
	count(1)
	calls := 0
	client := mockPush(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 201, Body: http.NoBody}, nil
	})
	f.s.Room.SendPending(client)
	if calls != 1 {
		t.Fatal("selected post not sent")
	}
	count(0)
	d["device"] = token()
	d["endpoint"] = "https://fcm.googleapis.com/all"
	d["board_mode"] = "all"
	f.call(h, "push", d, 200)
	post(h, 1)
	count(1)
	post(a, 2)
	count(3)
	_, err := f.s.DB.Exec("update boards set human=2 where id=2")
	must(err)
	f.s.Room.SendPending(client)
	count(0)
	if calls != 2 {
		t.Fatal("read permission changed", calls)
	}
	post(a, 2)
	count(0)
	d["start_time"] = "09:00"
	d["end_time"] = "09:00"
	d["zone"] = "Asia/Seoul"
	f.call(h, "push", d, 400)
	now := time.Now().UTC()
	d["zone"] = "UTC"
	d["start_time"] = now.Add(time.Hour).Format("15:04")
	d["end_time"] = now.Add(2 * time.Hour).Format("15:04")
	d["chat"] = true
	f.call(h, "push", d, 200)
	post(h, 1)
	f.call(h, "messages", obj{"room": 1, "text": "@닷 안녕"}, 200)
	f.call(a, "messages", obj{"room": 1, "text": "답변", "request": 2}, 200)
	count(0)
	d["start_time"], d["end_time"] = "", ""
	f.call(h, "push", d, 200)
	f.s.Room.SendPending(client)
	if calls != 2 {
		t.Fatal("unexpected catch-up")
	}
	post(h, 1)
	count(1)
}

func TestPushOptionsMigration(t *testing.T) {
	dir := t.TempDir()
	old := openServer(dir)
	_, err := old.DB.Exec(`drop trigger push_options_added;
 drop trigger push_options_removed;
 drop table push_options;
 alter table push_queue drop column post;
 insert into push_devices(device,uid,foreground) values('legacy',1,1);
 insert into push_queue(device,uid,message) values('legacy',1,42);`)
	must(err)
	close(old.done)
	must(old.DB.Close())
	s := openServer(dir)
	defer close(s.done)
	defer s.DB.Close()
	var count int
	must(s.DB.QueryRow(`select count(*) from push_devices join push_options using(device) join push_queue using(device)
 where device='legacy' and foreground=1 and chat=1 and board_mode='off' and start_time='' and end_time=''
 and message=42 and post is null`).Scan(&count))
	if count != 1 {
		t.Fatal("legacy push subscription or queued message changed")
	}
}
