package server

import (
	"encoding/json"
	"testing"
)

func TestRoomHistory(t *testing.T) {
	f := setup(t)
	key := f.user("검색자", "human", "")
	f.s.Transaction(func(t tx) any {
		uid := t.One("select id from users where name='검색자'").Num("id")
		t.Run(`with recursive n(i) as (select 1 union all select i+1 from n where i<601)
			insert into messages(room,uid,text) select 1,?,case when i=101 then '한글 ABC 50%_' else '항목 '||i end from n`, uid)
		t.Run("insert into messages(room,uid,text) values(2,?,'한글 ABC 50%_')", uid)
		return nil
	})
	search := func(query string, before int) (int, []obj) {
		var page struct {
			Before int
			Hits   []obj
		}
		must(json.Unmarshal([]byte(f.call(key, "messages/search", obj{"room": 1, "query": query, "before": before}, 200)), &page))
		return page.Before, page.Hits
	}
	before, hits := search("한글 abc 50%_", 0)
	if before != 102 || len(hits) != 0 {
		t.Fatal(before, hits)
	}
	before, hits = search("한글 abc 50%_", before)
	if before != 0 || len(hits) != 1 || hits[0].Num("id") != 101 {
		t.Fatal(before, hits)
	}
	before, hits = search("항목", 0)
	if len(hits) != 25 || before != 577 {
		t.Fatal(before, hits)
	}
	_, hits = search("항목", before)
	if hits[0].Num("id") != 576 {
		t.Fatal(hits)
	}
	f.call(key, "messages/search", obj{"room": 2, "query": "한글"}, 403)
	f.call(key, "messages/search", obj{"room": 1, "query": "  "}, 400)
	f.call(key, "messages?room=1&around=602", nil, 404)
	var around struct {
		Messages     []obj
		Older, Newer bool
	}
	must(json.Unmarshal([]byte(f.call(key, "messages?room=1&around=101", nil, 200)), &around))
	if !around.Older || !around.Newer || len(around.Messages) != 100 || around.Messages[49].Num("id") != 101 {
		t.Fatal("incorrect search context")
	}
	var rows []obj
	must(json.Unmarshal([]byte(f.call(key, "messages?room=1&after=151&forward=1", nil, 200)), &rows))
	if len(rows) != 100 || rows[0].Num("id") != 152 || rows[99].Num("id") != 251 {
		t.Fatal("noncontiguous forward page")
	}
}
