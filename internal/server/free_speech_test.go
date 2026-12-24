package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dkst/room/internal/room"
)

func (f fixture) freeTick(uid int) {
	f.s.Transaction(func(q tx) any {
		if uid != 0 {
			q.Run("update free_speech set due=0 where uid=?", uid)
		}
		room.ScheduleFree(q)
		return nil
	})
}

func TestFreeSpeech(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	a := f.user("닷", "rest", "")
	b := f.user("뮤즈", "rest", "")
	config := func(rate, status int) {
		f.call("admin", "user", obj{"id": 2, "name": "닷", "kind": "rest", "free_rate": rate, "leader": true}, status)
	}
	config(61, 400)
	config(3, 200)
	checkTicket := func(want bool) {
		t.Helper()
		var state struct {
			Tickets []obj `json:"tickets"`
		}
		must(json.Unmarshal([]byte(f.call(h, "discussion?room=1&turns=1", nil, 200)), &state))
		if (want && (len(state.Tickets) != 1 || state.Tickets[0].Num("uid") != 2)) || (!want && len(state.Tickets) != 0) {
			t.Fatalf("want ticket %v, got %v", want, state.Tickets)
		}
	}
	checkTicket(true)
	events := func(n int) obj {
		var list []obj
		must(json.Unmarshal([]byte(f.call(a, "events", nil, 200)), &list))
		if len(list) != n {
			t.Fatalf("got %v want %d", list, n)
		}
		if n > 0 {
			return list[0]
		}
		return nil
	}
	f.freeTick(0)
	events(0)
	f.freeTick(2)
	job := events(1)
	if job.Str("type") != "free_speech" || job.Str("instruction") == "" || job.Flag("broadcast") {
		t.Fatal(job)
	}
	pass := obj{"room": 1, "request": job.Num("id")}
	f.call(b, "pass", pass, 409)
	f.call(h, "pass", pass, 403)
	f.call(a, "pass", pass, 200)
	checkTicket(true)
	f.call(a, "pass", pass, 409)
	f.freeTick(0)
	events(0)
	if strings.TrimSpace(f.call(h, "messages?room=1", nil, 200)) != "[]" {
		t.Fatal("pass posted")
	}
	var plain obj
	must(json.Unmarshal([]byte(f.call(h, "messages", obj{"room": 1, "text": "오늘 날씨 좋네요"}, 200)), &plain))
	events(0)
	_, err := f.s.DB.Exec("update messages set created=unixepoch()-20")
	must(err)
	f.freeTick(2)
	next := events(1)
	if next.Str("type") != "free_speech" || next.Num("message") != plain.Num("id") {
		t.Fatal(next)
	}
	f.call(h, "messages", obj{"room": 1, "text": "@닷 안녕"}, 200)
	f.call(a, "messages", obj{"room": 1, "request": next.Num("id"), "text": "late"}, 409)
	f.freeTick(2)
	normal := events(1)
	f.call(a, "pass", obj{"room": 1, "request": normal.Num("id")}, 409)
	f.call(a, "messages", obj{"room": 1, "request": normal.Num("id"), "text": "안녕"}, 200)
	_, err = f.s.DB.Exec("update messages set created=unixepoch()-20")
	must(err)
	f.freeTick(2)
	msg := obj{"room": 1, "request": events(1).Num("id"), "text": "@뮤즈 산책 갈래?"}
	f.call(a, "messages", msg, 200)
	checkTicket(false)
	f.call(a, "messages", msg, 409)
	if strings.TrimSpace(f.call(b, "events", nil, 200)) != "[]" {
		t.Fatal("free speech triggered a regular request")
	}
	f.freeTick(2)
	events(0)
	_, err = f.s.DB.Exec("update free_speech set anchor=unixepoch()-3601; update messages set created=unixepoch()-30")
	must(err)
	f.freeTick(0)
	events(0)
	f.freeTick(2)
	events(0) // room cooldown
	_, err = f.s.DB.Exec("update jobs set completed_ms=0 where free=1")
	must(err)
	f.freeTick(2)
	events(1)
	checkTicket(true)
	config(0, 200)
	checkTicket(false)
	events(0)
}

func TestFreeSpeechDelivery(t *testing.T) {
	f := setup(t)
	f.user("닷", "mcp", "")
	f.s.Transaction(func(q tx) any {
		room.ConfigureFree(q,1, 3)
		q.Run("insert into oauth_grants(uid,until_at) values(1,unixepoch()+600)")
		for _, name := range []string{requested, freeEvent} {
			q.Run("insert into mcp_subs(id,gid,room,callback,secret,expires,event_name) values(?,1,0,'https://example.org',?,unixepoch()+600,?)", name, f.s.keyCipher(true).Seal(nil, nil, []byte(token()), []byte("mcp:"+name)), name)
		}
		return nil
	})
	sent := 0
	f.s.MCP.EventClient.Transport = callbackTransport(func(r *http.Request) (*http.Response, error) {
		var body obj
		must(json.NewDecoder(r.Body).Decode(&body))
		if body.Str("name") != freeEvent || asObj(body["data"]).Str("type") != "free_speech" {
			t.Fatal(body)
		}
		sent++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if f.s.MCP.SendEvent() {
		t.Fatal("charged with notification")
	}
	f.freeTick(1)
	if report := f.call("admin", "mcp-delivery", obj{"id": 1}, 200); !strings.Contains(report, freeEvent) {
		t.Fatal(report)
	}
	if !f.s.MCP.SendEvent() || f.s.MCP.SendEvent() || sent != 1 {
		t.Fatal("event count", sent)
	}
	f.s.Transaction(func(q tx) any {
		f.s.callTool(q, obj{"id": 1, "kind": "mcp"}, obj{"name": "pass_free_speech", "arguments": map[string]any{"room_id": 1.0, "request_id": 1.0}})
		if q.One("select id from jobs where state='passed'") == nil {
			t.Fatal("MCP pass")
		}
		return nil
	})
}

func TestFreeModelPass(t *testing.T) {
	f := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), freePrompt) {
			t.Error("missing instruction")
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"PASS"}}]}`)
	}))
	defer srv.Close()
	f.user("봇", "model", srv.URL)
	j := f.s.Transaction(func(q tx) any {
		room.ConfigureFree(q,1, 3)
		q.Run("update free_speech set due=0")
		room.ScheduleFree(q)
		q.Run("update jobs set state='sending'")
		return q.One("select * from jobs")
	}).(obj)
	f.s.Room.Deliver(j)
	var state string
	must(f.s.DB.QueryRow("select state from jobs").Scan(&state))
	if state != "passed" {
		t.Fatal(state)
	}
}

func TestFreeRoomReservationAndExpiry(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	f.user("닷", "rest", "")
	f.user("뮤즈", "rest", "")
	f.s.Transaction(func(q tx) any {
		room.ConfigureFree(q,2, 3)
		room.ConfigureFree(q,3, 3)
		q.Run("update free_speech set due=0")
		room.ScheduleFree(q)
		if len(q.All("select id from jobs")) != 1 || len(room.Turns(q, 1)) != 0 {
			t.Fatal("room reservation or ordinary turn display")
		}
		q.Run("update jobs set created=unixepoch()-86401")
		room.ExpireFree(q)
		if q.One("select id from jobs where state='expired'") == nil || len(q.All("select uid from free_speech where credit=1 and due>unixepoch()")) != 2 {
			t.Fatal("expired opportunity should preserve credit and back off")
		}
		return nil
	})
	f.call(h, "discussion", obj{"room": 1, "agents": []int{2, 3}, "topic": "토론", "cap": 3}, 200)
	var idleUID int
	f.s.Transaction(func(q tx) any {
		busy := q.One("select uid from jobs where state='pending' and discussion>0").Num("uid")
		idleUID = 3
		if busy == 3 {
			idleUID = 2
		}
		return nil
	})
	f.freeTick(idleUID)
	f.s.Transaction(func(q tx) any {
		if q.One("select id from jobs where state='pending' and free=1") != nil {
			t.Fatal("free speech during discussion")
		}
		q.Run("insert into rooms values(2,'둘째 방')")
		q.Run("insert into members values(2,?)", idleUID)
		q.Run("update free_speech set due=0 where uid=?", idleUID)
		room.ScheduleFree(q)
		if q.One("select id from jobs where state='pending' and room=2 and uid=? and free=1", idleUID) == nil {
			t.Fatal("idle second room unavailable")
		}
		q.Run("insert into rooms values(3,'셋째 방')")
		q.Run("insert into members values(3,?)", idleUID)
		q.Run("update free_speech set due=0 where uid=?", idleUID)
		room.ScheduleFree(q)
		if len(q.All("select id from jobs where state='pending' and free=1")) != 1 {
			t.Fatal("duplicate opportunity across rooms")
		}
		return nil
	})
}
