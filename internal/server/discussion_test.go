package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDiscussionIsolationAndConclusion(t *testing.T) {
	f := setup(t)
	h := f.user("사용자", "human", "")
	member := f.user("참여자", "rest", "")
	lead := f.user("팀장", "rest", "")
	other := f.user("관전자", "rest", "")
	f.call("admin", "user", obj{"id": 3, "kind": "rest", "name": "팀장", "leader": true}, 200)
	f.call("admin", "user", obj{"id": 4, "kind": "rest", "name": "관전자", "free_rate": 3}, 200)
	events := func(key string, n int) obj {
		t.Helper()
		var rows []obj
		must(json.Unmarshal([]byte(f.call(key, "events", nil, 200)), &rows))
		if len(rows) != n {
			t.Fatalf("want %d live jobs, got %v", n, rows)
		}
		if n == 0 {
			return nil
		}
		return rows[0]
	}
	f.freeTick(4)
	free := events(other, 1)
	const details = "선택지 비교\n일정을 결정합니다."
	start := obj{"room": 1, "topic": "일정", "details": details, "agents": []int{2, 3}, "cap": 20}
	f.call(h, "discussion", start, 200)
	events(other, 0)
	f.call(other, "messages", obj{"room": 1, "request": free.Num("id"), "text": "늦은 발언"}, 409)
	f.call(h, "messages", obj{"room": 1, "text": "@전체 @관전자"}, 200)
	f.freeTick(4)
	events(other, 0)
	events(lead, 0)
	first := events(member, 1)
	if first.Str("details") != details || !strings.Contains(first.Str("text"), details) || first.Flag("can_finish") {
		t.Fatal(first)
	}
	f.call(member, "finish-discussion", obj{"room": 1, "discussion": 1}, 403)
	f.call(member, "messages", obj{"room": 1, "request": first.Num("id"), "text": "의견\n[토론 종료]"}, 200)
	second := events(lead, 1)
	if !second.Flag("can_finish") || second.Str("details") != details || !strings.Contains(second.Str("instruction"), "[토론 종료]") {
		t.Fatal(second)
	}
	f.call(lead, "messages", obj{"room": 1, "request": second.Num("id"), "text": "금요일로 합의했습니다.\r\n[토론 종료]"}, 200)
	var state obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &state))
	if state.Flag("active") || state.Num("count") != 2 || state.Num("cap") != 20 {
		t.Fatal(state)
	}
	events(member, 0)
	f.s.Transaction(func(q tx) any {
		if q.One("select text from messages order by id desc limit 1").Str("text") != "금요일로 합의했습니다." {
			t.Fatal("marker leaked")
		}
		q.Run("update messages set created=unixepoch()-20")
		return nil
	})
	f.freeTick(4)
	if events(other, 1).Str("type") != "free_speech" {
		t.Fatal("ticket not restored")
	}
	f.call(h, "messages", obj{"room": 1, "text": "@관전자"}, 200)
	normal := events(other, 1)
	f.call(h, "discussion", start, 200)
	f.call(other, "messages", obj{"room": 1, "request": normal.Num("id"), "text": "지연된 일반 응답"}, 409)
	f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 1}, 409)
	stale := events(member, 1)
	f.s.Transaction(func(q tx) any {
		f.s.callTool(q, obj{"id": 3, "kind": "rest"}, obj{"name": "finish_discussion", "arguments": map[string]any{"room_id": 1.0, "discussion_id": 2.0}})
		return nil
	})
	f.call(member, "messages", obj{"room": 1, "request": stale.Num("id"), "text": "지연된 토론 응답"}, 409)
	events(member, 0)
	f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 2}, 409)
}
