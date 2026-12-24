package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoardPermissionsAndComments(t *testing.T) {
	f := setup(t)
	h := f.user("사람", "human", "")
	a := f.user("닷", "rest", "")
	b := f.user("뮤즈", "rest", "")
	f.call(h, "posts", obj{"board": 2, "title": "비공개", "text": "자료"}, 200)
	f.call(a, "posts", obj{"board": 2, "title": "보고", "text": "초안"}, 200)
	post := obj{"board": 2, "post": 2, "revision": 1, "title": "보고", "text": "수정"}
	f.call(b, "posts/edit", post, 403)
	f.call(h, "posts/edit", post, 403)
	f.call("admin", "board-edit", post, 200)
	f.call(a, "posts/edit", post, 409)
	f.call(h, "comments", obj{"board": 2, "post": 2, "text": "@닷 @뮤즈 확인"}, 200)
	for _, k := range []string{a, b} {
		if strings.Count(f.call(k, "comment-notices", nil, 200), "\"comment\"") != 1 {
			t.Fatal("author or mention notice")
		}
	}
	_, err := f.s.DB.Exec("update boards set agent=2 where id=2")
	must(err)
	if strings.Contains(f.call(a, "posts?board=2", nil, 200), "비공개") || f.call(b, "comment-notices", nil, 200) != "[]\n" {
		t.Fatal("write-only leak")
	}
	post["revision"] = 2
	f.call(a, "posts/edit", post, 200)
	f.call(b, "comments?board=2&post=2", nil, 404)
	f.call(a, "comments?board=2&post=2", nil, 200)
	f.call(a, "comments", obj{"board": 2, "post": 2, "parent": 1, "text": "완료"}, 200)
	f.call(h, "comments", obj{"board": 2, "post": 1, "parent": 1, "text": "다른 글"}, 400)
	f.call(a, "comments", obj{"board": 2, "post": 2, "parent": 2, "text": "깊이 초과"}, 400)
	del := obj{"board": 2, "post": 2, "comment": 1, "revision": 1}
	f.call(a, "comments/delete", del, 403)
	f.call("admin", "board-delete-comment", del, 200)
	rows := f.call(a, "comments?board=2&post=2", nil, 200)
	if !strings.Contains(rows, "완료") || strings.Contains(rows, "확인") || !strings.Contains(rows, "\"deleted\":1") {
		t.Fatal(rows)
	}
	if f.call(a, "comment-notices", nil, 200) != "[]\n" {
		t.Fatal("deleted notice")
	}
}

func TestDeletePost(t *testing.T) {
	f := setup(t)
	author := f.user("작성자", "rest", "")
	other := f.user("참여자", "human", "")
	entry := obj{"board": 2, "title": "공지", "text": "내용"}
	f.call(author, "posts", entry, 200)
	f.call(other, "comments", obj{"board": 2, "post": 1, "text": "댓글"}, 200)
	del := obj{"board": 2, "post": 1, "revision": 1}
	f.call(other, "posts/delete", del, 403)
	f.call(author, "posts/delete", obj{"board": 2, "post": 1, "revision": 2}, 409)
	f.call(author, "posts/delete", del, 200)
	f.call(author, "comments?board=2&post=1", nil, 404)
	if f.call(author, "posts?board=2", nil, 200) != "[]\n" {
		t.Fatal("deleted post still listed")
	}
	var remaining int
	must(f.s.DB.QueryRow("select (select count(*) from comments)+(select count(*) from comment_notices)").Scan(&remaining))
	if remaining != 0 {
		t.Fatal("comments or notices left behind")
	}
	f.call(author, "posts", entry, 200)
	f.call(author, "comments?board=2&post=2", nil, 200)
}

func TestRetentionPreviewAndDailySweep(t *testing.T) {
	f := setup(t)
	h := f.user("사용자", "human", "")
	now := time.Now().Unix()
	_, err := f.s.DB.Exec(`
 insert into images(id,room,uid,data,uploaded) values(1,1,1,'shared',1),(2,1,1,'unshared',1),(3,1,1,'expired',1),(4,1,1,'fresh',unixepoch());
 insert into messages(id,room,uid,text,image,created) values(1,1,1,'old',1,1),(2,1,1,'recent',1,unixepoch()),(3,1,1,'keep text',3,unixepoch()-172800),(4,1,1,'pending',0,1),(5,1,1,'last',2,1);
 insert into jobs(room,uid,message) values(1,1,4);
 insert into posts(board,uid,title,text,created) values(2,1,'active','one',1),(2,1,'expire','two',1);
 insert into comments(post,uid,text,created) values(2,1,'old',1);
 insert into mcp_delivery_log(job,at) values(1,1);
 `)
	must(err)
	f.call(h, "comments", obj{"board": 2, "post": 1, "text": "new"}, 200)
	f.s.runRetention(now)
	cfg := obj{"chat": 7, "boards": 7, "images": 1, "logs": 1}
	f.call("admin", "retention-save", cfg, 409)
	var preview obj
	must(json.Unmarshal([]byte(f.call("admin", "retention-preview", cfg, 200)), &preview))
	for key, want := range map[string]int{"chat": 2, "images": 2, "boards": 1, "comments": 1, "logs": 1} {
		if preview.Num(key) != want {
			t.Fatalf("%s: %v", key, preview)
		}
	}
	cfg["confirmation"] = preview.Str("confirmation")
	cfg["chat"] = 0
	f.call("admin", "retention-save", cfg, 409)
	cfg["chat"] = 7
	f.call("admin", "retention-save", cfg, 200)
	f.s.runRetention(now)
	check := func(query string, want int) {
		t.Helper()
		var got int
		must(f.s.DB.QueryRow(query).Scan(&got))
		if got != want {
			t.Fatalf("%s: got %d want %d", query, got, want)
		}
	}
	check("select count(*) from images where id in(1,4)", 2)
	check("select count(*) from images", 2)
	check("select count(*) from messages where id=3 and image=0 and image_expired=1 and text='keep text'", 1)
	check("select count(*) from messages", 3)
	check("select count(*) from posts", 1)
	check("select count(*) from comments", 1)
	check("select count(*) from mcp_delivery_log", 0)
	f.call(h, "posts", obj{"board": 2, "title": "next", "text": "new"}, 200)
	f.call(h, "messages", obj{"room": 1, "text": "new"}, 200)
	check("select max(id) from posts", 3)
	check("select max(id) from messages", 6)
	_, err = f.s.DB.Exec("update jobs set state='done'")
	must(err)
	f.s.runRetention(now + 3600)
	check("select count(*) from messages where id=4", 1)
	f.s.runRetention(now + 86400)
	check("select count(*) from messages where id=4", 0)
}

func TestRetentionUpgrade(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "room.db"))
	must(err)
	_, err = db.Exec(`create table images(id integer primary key,room integer,uid integer,data text);
 insert into images values(1,1,1,'legacy');
 create table posts(id integer primary key,board integer,uid integer,title text,text text,created integer);
 insert into posts values(1,1,1,'old','legacy',1);
 create table messages(id integer primary key,room integer,uid integer,text text,image integer,created integer,discussion integer);
 insert into messages values(1,1,1,'legacy',1,1,0)`)
	must(err)
	must(db.Close())
	for range 2 {
		s := openServer(dir)
		s.runRetention(time.Now().Unix())
		var count int
		must(s.DB.QueryRow(`select count(*) from posts p,messages m,images i,retention r where p.revision=1 and m.image_expired=0 and i.data='legacy' and i.uploaded>0 and r.last_run=0 and r.chat+r.images+r.boards+r.logs=0`).Scan(&count))
		close(s.done)
		must(s.DB.Close())
		if count != 1 {
			t.Fatal("upgrade lost data or enabled expiry")
		}
	}
}

func TestWebhookCommentNotice(t *testing.T) {
	f := setup(t)
	events := make(chan obj, 2)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg obj
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		events <- msg
	}))
	defer mock.Close()
	h := f.user("이름", "human", "")
	hook := f.user("알림", "webhook", mock.URL)
	f.call(hook, "posts", obj{"board": 2, "title": "test", "text": "test"}, 200)
	f.call(h, "comments", obj{"board": 2, "post": 1, "text": "@알림 본문"}, 200)
	f.call("admin", "listen", obj{"addr": "127.0.0.1:0"}, 200)
	go f.s.Room.CommentLoop()
	select {
	case msg := <-events:
		if msg.Str("type") != "agentroom.comment" || msg.Num("comment") != 1 || msg["text"] != nil {
			t.Fatal(msg)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("missing webhook")
	}
}
