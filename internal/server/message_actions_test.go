package server

import (
	"encoding/json"
	"testing"
)

func TestMessageReactionsVisibleToAgents(t *testing.T) {
	f := setup(t)
	human := f.user("사용자", "human", "")
	agentA := f.user("에이전트A", "rest", "")
	agentB := f.user("에이전트B", "rest", "")

	// User calls agentA and agentA replies.
	var userMsg obj
	must(json.Unmarshal([]byte(f.call(human, "messages", obj{"room": 1, "text": "@에이전트A 안녕"}, 200)), &userMsg))
	var evs []obj
	must(json.Unmarshal([]byte(f.call(agentA, "events", nil, 200)), &evs))
	var replyMsg obj
	must(json.Unmarshal([]byte(f.call(agentA, "messages", obj{"room": 1, "request": evs[0].Num("id"), "text": "안녕하세요!"}, 200)), &replyMsg))
	replyID := replyMsg.Num("id")

	// Human cannot react to human message; agents cannot react.
	f.call(human, "messages/react", obj{"room": 1, "message": userMsg.Num("id"), "reaction": "like"}, 400)
	f.call(agentA, "messages/react", obj{"room": 1, "message": replyID, "reaction": "like"}, 403)

	// Human likes agentA's reply.
	var res obj
	must(json.Unmarshal([]byte(f.call(human, "messages/react", obj{"room": 1, "message": replyID, "reaction": "like"}, 200)), &res))
	if res.Num("likes") != 1 || res.Num("dislikes") != 0 || res.Str("my_reaction") != "like" {
		t.Fatalf("unexpected react response: %v", res)
	}

	// Both agentA and agentB see the reaction in GET /messages.
	for _, key := range []string{agentA, agentB} {
		var msgs []obj
		must(json.Unmarshal([]byte(f.call(key, "messages?room=1", nil, 200)), &msgs))
		var target obj
		for _, m := range msgs {
			if m.Num("id") == replyID {
				target = m
				break
			}
		}
		if target == nil || target.Num("likes") != 1 || target.Num("dislikes") != 0 {
			t.Fatalf("agent did not see like reaction: %v", target)
		}
		reactions, ok := target["reactions"].([]any)
		if !ok || len(reactions) != 1 || asObj(reactions[0]).Str("reaction") != "like" {
			t.Fatalf("unexpected reactions array: %v", target["reactions"])
		}
	}

	// Switching to dislike updates counts.
	must(json.Unmarshal([]byte(f.call(human, "messages/react", obj{"room": 1, "message": replyID, "reaction": "dislike"}, 200)), &res))
	if res.Num("likes") != 0 || res.Num("dislikes") != 1 || res.Str("my_reaction") != "dislike" {
		t.Fatalf("unexpected switch to dislike: %v", res)
	}

	// Clicking dislike again toggles it off.
	must(json.Unmarshal([]byte(f.call(human, "messages/react", obj{"room": 1, "message": replyID, "reaction": "dislike"}, 200)), &res))
	if res.Num("likes") != 0 || res.Num("dislikes") != 0 || res.Str("my_reaction") != "" {
		t.Fatalf("unexpected toggle off: %v", res)
	}
}

func TestDeleteUserMessageBeforeAgentReads(t *testing.T) {
	f := setup(t)
	human1 := f.user("사용자1", "human", "")
	human2 := f.user("사용자2", "human", "")
	agent := f.user("봇", "rest", "")

	// Case 1: Message with mention can be deleted before agent fetches events or messages.
	var m1 obj
	must(json.Unmarshal([]byte(f.call(human1, "messages", obj{"room": 1, "text": "@봇 오타 취소"}, 200)), &m1))
	id1 := m1.Num("id")

	// Other user or agent cannot delete human1's message.
	f.call(human2, "messages/delete", obj{"room": 1, "message": id1}, 403)
	f.call(agent, "messages/delete", obj{"room": 1, "message": id1}, 403)

	// Before agent checks, deletable is true.
	var msgs []obj
	must(json.Unmarshal([]byte(f.call(human1, "messages?room=1", nil, 200)), &msgs))
	if len(msgs) != 1 || !msgs[0].Flag("deletable") {
		t.Fatalf("expected message to be deletable before agent sees it: %v", msgs)
	}

	// Deleting removes the message and cancels pending jobs.
	f.call(human1, "messages/delete", obj{"room": 1, "message": id1}, 200)
	var evs []obj
	must(json.Unmarshal([]byte(f.call(agent, "events", nil, 200)), &evs))
	if len(evs) != 0 {
		t.Fatalf("expected cancelled job after message delete, got %v", evs)
	}
	must(json.Unmarshal([]byte(f.call(human1, "messages?room=1", nil, 200)), &msgs))
	if len(msgs) != 0 {
		t.Fatalf("expected deleted message to be gone, got %v", msgs)
	}

	// Case 2: Once agent fetches the job via GET /events, message can no longer be deleted.
	var m2 obj
	must(json.Unmarshal([]byte(f.call(human1, "messages", obj{"room": 1, "text": "@봇 확인 후 삭제 시도"}, 200)), &m2))
	id2 := m2.Num("id")
	must(json.Unmarshal([]byte(f.call(agent, "events", nil, 200)), &evs))
	if len(evs) != 1 {
		t.Fatalf("expected 1 event, got %d", len(evs))
	}
	f.call(human1, "messages/delete", obj{"room": 1, "message": id2}, 409)

	// Case 3: Unmentioned message read by agent via GET /messages can no longer be deleted.
	var m3 obj
	must(json.Unmarshal([]byte(f.call(human1, "messages", obj{"room": 1, "text": "멘션 없는 메시지"}, 200)), &m3))
	id3 := m3.Num("id")
	f.call(agent, "messages?room=1", nil, 200)
	f.call(human1, "messages/delete", obj{"room": 1, "message": id3}, 409)

	// Discussion turns endpoint reports agent_read_id >= id3 so UI can hide delete buttons live.
	var disc obj
	must(json.Unmarshal([]byte(f.call(human1, "discussion?room=1&turns=1", nil, 200)), &disc))
	if disc.Num("agent_read_id") < id3 {
		t.Fatalf("expected agent_read_id >= %d, got %v", id3, disc["agent_read_id"])
	}
}
