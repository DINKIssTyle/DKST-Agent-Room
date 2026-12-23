package server

import (
	"encoding/json"
	"testing"

	"dkst/room/internal/room"
)

func TestAgentTurns(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	a := f.user("닷", "mcp", "")
	b := f.user("뮤즈", "rest", "")
	path := "discussion?room=1&turns=1"
	turns := func(want int) []obj {
		t.Helper()
		var state struct {
			Turns []obj `json:"turns"`
			Now   int64 `json:"now_ms"`
		}
		must(json.Unmarshal([]byte(f.call(h, path, nil, 200)), &state))
		if state.Now <= 0 || len(state.Turns) != want {
			t.Fatalf("want %d turns, got %+v", want, state)
		}
		return state.Turns
	}
	f.call(h, "discussion?room=9&turns=1", nil, 403)
	for _, got := range []string{f.call(h, "discussion?room=1", nil, 200), f.call(a, path, nil, 200)} {
		if got != "null\n" {
			t.Fatal(got)
		}
	}
	ask := func(text string) { f.call(h, "messages", obj{"room": 1, "text": text}, 200) }
	reply := func(key string, id int) {
		f.call(key, "messages", obj{"room": 1, "request": id, "text": "답변"}, 200)
	}
	exec := func(q string, args ...any) { _, err := f.s.DB.Exec(q, args...); must(err) }
	for i, ms := range []int{2000, 12000, 5000} {
		ask("@닷")
		v := turns(1)[0]
		if v.Num("uid") != 2 || v.Num("estimate_ms") != 0 || v.Num("started_ms") == 0 {
			t.Fatal(v)
		}
		reply(a, i+1)
		exec("update jobs set started_ms=completed_ms-? where id=?", ms, i+1)
	}
	ask("@전체 요청")
	first := turns(2)
	if first[0].Num("estimate_ms") != 5000 || first[1].Num("estimate_ms") != 0 {
		t.Fatal(first)
	}
	exec("update jobs set started_ms=started_ms-6000 where id=4")
	exec("update jobs set state='sent' where id=5")
	ask("@닷")
	exec("update jobs set state='sending' where id=6")
	if got := turns(2)[0]; got.Num("started_ms") != first[0].Num("started_ms")-6000 {
		t.Fatal(got)
	}
	reply(a, 4)
	if got := turns(2)[0]; got.Num("estimate_ms") != 5000 || got.Num("started_ms") < first[0].Num("started_ms") {
		t.Fatal(got)
	}
	reply(b, 5)
	turns(1)
	exec("update jobs set created=created-1000 where id=6")
	turns(0)
	ask("@닷")
	exec("update jobs set state='failed' where id=7")
	turns(0)
}

func TestRecentResponseMedian(t *testing.T) {
	f := setup(t)
	f.s.Transaction(func(tx tx) any {
		for i := 1; i <= 12; i++ {
			tx.Run("insert into jobs(uid,state,started_ms,completed_ms) values(1,'done',0,?)", 1000*i)
		}
		tx.Run("insert into jobs(uid,state,started_ms,completed_ms) values(1,'failed',0,90000),(1,'done',NULL,91000),(2,'done',0,92000)")
		if ms := room.ResponseEstimate(tx, 1); ms != 7500 {
			t.Fatalf("median %d", ms)
		}
		return nil
	})
}
