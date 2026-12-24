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
	events(member, 0)
	first := events(lead, 1)
	if first.Str("details") != details || !strings.Contains(first.Str("text"), details) || first.Flag("can_finish") || first.Str("instruction") != "" {
		t.Fatal(first)
	}
	f.call(member, "finish-discussion", obj{"room": 1, "discussion": 1}, 403)
	f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 1}, 409)
	// Leader cannot finish before every participant has spoken at least twice.
	f.call(lead, "messages", obj{"room": 1, "request": first.Num("id"), "text": "논점 제시\n[토론 종료]"}, 200)
	second := events(member, 1)
	if second.Flag("can_finish") || second.Str("details") != details {
		t.Fatal(second)
	}
	f.call(member, "messages", obj{"room": 1, "request": second.Num("id"), "text": "1차 의견\n[토론 종료]"}, 200)
	third := events(lead, 1)
	if third.Flag("can_finish") || third.Str("instruction") != "" {
		t.Fatal(third)
	}
	f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 1}, 409)
	f.call(lead, "messages", obj{"room": 1, "request": third.Num("id"), "text": "2차 정리"}, 200)
	fourth := events(member, 1)
	if fourth.Flag("can_finish") {
		t.Fatal(fourth)
	}
	f.call(member, "messages", obj{"room": 1, "request": fourth.Num("id"), "text": "2차 의견"}, 200)
	fifth := events(lead, 1)
	if !fifth.Flag("can_finish") || fifth.Str("details") != details || !strings.Contains(fifth.Str("instruction"), "[토론 종료]") {
		t.Fatal(fifth)
	}
	f.call(lead, "messages", obj{"room": 1, "request": fifth.Num("id"), "text": "금요일로 합의했습니다.\r\n[토론 종료]"}, 200)
	var state obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &state))
	if state.Flag("active") || state.Num("count") != 5 || state.Num("cap") != 20 || state.Str("agents") != "[3,2]" {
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
	f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 2}, 409)
	// Complete 2 rounds (4 turns) before finishing via MCP tool.
	for i := 0; i < 4; i++ {
		if i%2 == 0 {
			ev := events(lead, 1)
			f.call(lead, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "팀장 발언"}, 200)
		} else {
			ev := events(member, 1)
			f.call(member, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "참여자 발언"}, 200)
		}
	}
	stale := events(lead, 1)
	if !stale.Flag("can_finish") {
		t.Fatal(stale)
	}
	f.s.Transaction(func(q tx) any {
		f.s.callTool(q, obj{"id": 3, "kind": "rest"}, obj{"name": "finish_discussion", "arguments": map[string]any{"room_id": 1.0, "discussion_id": 2.0}})
		return nil
	})
	f.call(lead, "messages", obj{"room": 1, "request": stale.Num("id"), "text": "지연된 토론 응답"}, 409)
	events(lead, 0)
	f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 2}, 409)
}

func TestDiscussionLeaderFirstThreeAgentsAndExceptions(t *testing.T) {
	f := setup(t)
	h := f.user("사용자", "human", "")
	a1 := f.user("웬즈데이", "rest", "")
	a2 := f.user("프라이데이", "rest", "")
	lead := f.user("튜즈데이", "rest", "")
	f.call("admin", "user", obj{"id": 4, "kind": "rest", "name": "튜즈데이", "leader": true}, 200)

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

	// Start with [2, 3, 4] where 4 is leader; order must become [4, 2, 3].
	f.call(h, "discussion", obj{"room": 1, "topic": "KODEX", "agents": []int{2, 3, 4}, "cap": 20}, 200)
	order := []string{lead, a1, a2}
	for turn := 0; turn < 6; turn++ {
		key := order[turn%3]
		ev := events(key, 1)
		if ev.Flag("can_finish") {
			t.Fatalf("turn %d should not allow early finish: %v", turn+1, ev)
		}
		f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 1}, 409)
		f.call(key, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "발언"}, 200)
	}
	// 7th turn (count == 6) is leader's turn and early finish is now unlocked.
	seventh := events(lead, 1)
	if !seventh.Flag("can_finish") {
		t.Fatalf("turn 7 should allow early finish: %v", seventh)
	}
	f.call(lead, "finish-discussion", obj{"room": 1, "discussion": 1}, 200)

	// Exception 1: Human stop works immediately regardless of count.
	f.call(h, "discussion", obj{"room": 1, "topic": "즉시 중단", "agents": []int{2, 3, 4}, "cap": 20}, 200)
	events(lead, 1)
	f.call(h, "discussion", obj{"room": 1, "stop": true}, 200)
	var stopped obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &stopped))
	if stopped.Flag("active") {
		t.Fatal(stopped)
	}

	// Exception 2: Cap ends discussion even when cap < 2 * len(agents).
	f.call(h, "discussion", obj{"room": 1, "topic": "짧은 토론", "agents": []int{2, 3, 4}, "cap": 3}, 200)
	for turn := 0; turn < 3; turn++ {
		key := order[turn%3]
		ev := events(key, 1)
		if ev.Flag("can_finish") {
			t.Fatalf("capped turn %d should not allow early finish", turn+1)
		}
		f.call(key, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "짧은 발언"}, 200)
	}
	var capped obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &capped))
	if capped.Flag("active") || capped.Num("count") != 3 {
		t.Fatal(capped)
	}
}
