package server

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPollingEstimator(t *testing.T) {
	for _, tc := range []struct {
		gaps []int64
		want int64
	}{
		{[]int64{1000, 1000, 1000}, 0},
		{[]int64{59000, 61000, 60000, 60000}, 60000},
		{[]int64{500, 2500, 2500, 2500}, 2500},
		{[]int64{1000, 9000, 4000, 30000}, 0},
	} {
		if got := regularInterval(tc.gaps); got != tc.want {
			t.Errorf("%v: got %d want %d", tc.gaps, got, tc.want)
		}
	}
	var tracker pollTracker
	for i := int64(0); i <= 12; i++ {
		tracker.Observe(1, i*60000)
	}
	gaps, last, period := tracker.Stats(1)
	if gaps != 8 || period != 60000 {
		t.Fatal(gaps, last, period)
	}
	tracker.Observe(1, last+180000)
	if _, _, period := tracker.Stats(1); period != 0 {
		t.Fatal("stale cadence not reset")
	}
}

func TestPollingRoomStatus(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	rest := f.user("닷", "rest", "")
	f.user("뮤즈", "mcp", "")
	hook := f.user("후크", "webhook", "https://example.org")
	now := time.Now().UnixMilli()
	for _, uid := range []int{2, 3, 4} {
		for i := int64(4); i > 0; i-- {
			f.s.Room.Polling.Observe(uid, now-i*60000)
		}
	}
	// Empty reads via both protocols train the same clock.
	f.call(rest, "events", nil, 200)
	f.call(hook, "events", nil, 200)
	f.s.Transaction(func(tx tx) any {
		f.s.callTool(tx, obj{"id": 3, "kind": "mcp"}, obj{"name": "get_pending_requests"})
		return nil
	})
	type status struct{ Polls, Turns []obj }
	read := func() status {
		var state status
		must(json.Unmarshal([]byte(f.call(h, "discussion?room=1&turns=1", nil, 200)), &state))
		return state
	}
	idle := read()
	hookGaps, _, _ := f.s.Room.Polling.Stats(4)
	if len(idle.Polls) != 2 || len(idle.Turns) != 0 || hookGaps != 3 {
		t.Fatal(idle)
	}
	for _, p := range idle.Polls {
		if p.Num("interval_ms") != 60000 || p.Num("checked_ms") < int(now) {
			t.Fatal(p)
		}
	}
	f.call(h, "messages", obj{"room": 1, "text": "@닷 안녕"}, 200)
	if active := read(); len(active.Turns) != 1 || pack(active.Polls) != pack(idle.Polls) {
		t.Fatal(active)
	}
	f.call(rest, "messages", obj{"room": 1, "request": 1, "text": "답변"}, 200)
	if done := read(); len(done.Turns) != 0 || pack(done.Polls) != pack(idle.Polls) {
		t.Fatal(done)
	}
	f.s.Transaction(func(tx tx) any {
		gid := tx.Run("insert into oauth_grants(uid,until_at) values(3,unixepoch()+3600)")
		tx.Run("insert into mcp_subs(id,gid,room,expires) values('sub',?,2,unixepoch()+3600)", gid)
		if len(f.s.Room.Polling.Predictions(tx, 1, now+120000)) != 2 {
			t.Fatal("wrong room suppressed or stopped early")
		}
		tx.Run("update mcp_subs set room=0")
		if got := f.s.Room.Polling.Predictions(tx, 1, now+120000); len(got) != 1 || got[0].Num("uid") != 2 {
			t.Fatal(got)
		}
		if len(f.s.Room.Polling.Predictions(tx, 1, now+181000)) != 0 {
			t.Fatal("stale prediction")
		}
		return nil
	})
	f.call("admin", "issue", obj{"id": 2}, 200)
	if len(read().Polls) != 0 {
		t.Fatal("reissued key retained clock")
	}
}
