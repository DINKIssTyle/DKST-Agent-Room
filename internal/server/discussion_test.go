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

	// Start with [2, 3, 4] where 4 is leader; leader must go first and non-leaders are shuffled.
	f.call(h, "discussion", obj{"room": 1, "topic": "KODEX", "agents": []int{2, 3, 4}, "cap": 20}, 200)
	var firstDisc obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &firstDisc))
	var firstAgents []int
	must(json.Unmarshal([]byte(firstDisc.Str("agents")), &firstAgents))
	if len(firstAgents) != 3 || firstAgents[0] != 4 {
		t.Fatalf("leader must be first: %v", firstAgents)
	}
	byID := map[int]string{2: a1, 3: a2, 4: lead}
	order := []string{byID[firstAgents[0]], byID[firstAgents[1]], byID[firstAgents[2]]}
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
	// Also verify the next discussion avoids repeating the previous order.
	f.call(h, "discussion", obj{"room": 1, "topic": "즉시 중단", "agents": []int{2, 3, 4}, "cap": 20}, 200)
	var secondDisc obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &secondDisc))
	if secondDisc.Str("agents") == firstDisc.Str("agents") {
		t.Fatalf("consecutive discussion repeated order: %s", secondDisc.Str("agents"))
	}
	events(lead, 1)
	f.call(h, "discussion", obj{"room": 1, "stop": true}, 200)
	var stopped obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &stopped))
	if stopped.Flag("active") {
		t.Fatal(stopped)
	}

	// Exception 2: Cap ends discussion even when cap < 2 * len(agents).
	f.call(h, "discussion", obj{"room": 1, "topic": "짧은 토론", "agents": []int{2, 3, 4}, "cap": 3}, 200)
	var thirdDisc obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &thirdDisc))
	if thirdDisc.Str("agents") == secondDisc.Str("agents") {
		t.Fatalf("third discussion repeated second order: %s", thirdDisc.Str("agents"))
	}
	var thirdAgents []int
	must(json.Unmarshal([]byte(thirdDisc.Str("agents")), &thirdAgents))
	thirdOrder := []string{byID[thirdAgents[0]], byID[thirdAgents[1]], byID[thirdAgents[2]]}
	for turn := 0; turn < 3; turn++ {
		key := thirdOrder[turn%3]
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

func TestDiscussionHumanTurnAndPass(t *testing.T) {
	f := setup(t)
	h := f.user("주인님", "human", "")
	member := f.user("웬즈데이", "rest", "")
	lead := f.user("튜즈데이", "rest", "")
	f.call("admin", "user", obj{"id": 3, "kind": "rest", "name": "튜즈데이", "leader": true}, 200)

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

	// Pass human (1) first in input; server must place leader (3) first, agent (2) second, human (1) last.
	f.call(h, "discussion", obj{"room": 1, "topic": "사용자 참여 토론", "agents": []int{1, 2, 3}, "cap": 20}, 200)
	var disc obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Str("agents") != "[3,2,1]" || disc.Num("waiting") != 0 {
		t.Fatalf("unexpected discussion state: %v", disc)
	}
	// Passing when it's not human's turn must fail with 409.
	f.call(h, "discussion", obj{"room": 1, "pass": true}, 409)

	// Round 1: leader -> member -> human (speaks).
	ev := events(lead, 1)
	f.call(lead, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "팀장 1차"}, 200)
	ev = events(member, 1)
	f.call(member, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "참여자 1차"}, 200)

	// Now it's human's turn: waiting == 1, no agent jobs queued.
	events(lead, 0)
	events(member, 0)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Num("waiting") != 1 || disc.Num("count") != 2 {
		t.Fatalf("expected human waiting: %v", disc)
	}
	// Human replies -> recorded with discussion=1 and advances to leader.
	f.call(h, "messages", obj{"room": 1, "text": "사용자 의견입니다."}, 200)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Num("waiting") != 0 || disc.Num("count") != 3 {
		t.Fatalf("expected turn advanced after human reply: %v", disc)
	}

	// Round 2: leader -> member -> human (passes without message).
	ev = events(lead, 1)
	if !strings.Contains(ev.Str("text"), "사용자 의견입니다.") {
		t.Fatalf("leader should receive human's message: %v", ev)
	}
	f.call(lead, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "팀장 2차"}, 200)
	ev = events(member, 1)
	f.call(member, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "참여자 2차"}, 200)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Num("waiting") != 1 {
		t.Fatalf("expected human waiting in round 2: %v", disc)
	}
	f.call(h, "discussion", obj{"room": 1, "pass": true}, 200)

	// Round 3: leader's turn with count == 6 == 2 * len(agents) -> can_finish is unlocked.
	ev = events(lead, 1)
	if !ev.Flag("can_finish") {
		t.Fatalf("leader should be able to finish after 2 full rounds: %v", ev)
	}
	f.call(lead, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "결론입니다.\n[토론 종료]"}, 200)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Flag("active") || disc.Num("waiting") != 0 {
		t.Fatalf("discussion should be closed: %v", disc)
	}

	// Stopping while waiting on human must deactivate discussion cleanly.
	h2 := f.user("부관리자", "human", "")
	f.call(h, "discussion", obj{"room": 1, "topic": "다중 사용자 토론", "agents": []int{1, 4, 3}, "cap": 10}, 200)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Str("agents") != "[3,1,4]" {
		t.Fatalf("expected leader then both humans: %v", disc)
	}
	ev = events(lead, 1)
	f.call(lead, "messages", obj{"room": 1, "request": ev.Num("id"), "text": "팀장 발언"}, 200)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Num("waiting") != 1 {
		t.Fatalf("expected waiting on first human: %v", disc)
	}
	// Second human cannot pass during first human's turn.
	f.call(h2, "discussion", obj{"room": 1, "pass": true}, 409)
	f.call(h, "discussion", obj{"room": 1, "pass": true}, 200)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Num("waiting") != 4 {
		t.Fatalf("expected waiting on second human: %v", disc)
	}
	f.call(h, "discussion", obj{"room": 1, "stop": true}, 200)
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &disc))
	if disc.Flag("active") || disc.Num("waiting") != 0 {
		t.Fatalf("stop during human wait failed: %v", disc)
	}
}
