package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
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
	_, err = db.Exec(`create table boards(id integer primary key,room integer,name text,human integer,agent integer);
 insert into boards values(1,0,'공용 자료실',3,1);
 insert into boards values(2,1,'라운지 게시판',3,3);
 create table images(id integer primary key,room integer,uid integer,data text);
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
		var noticeBoards int
		must(s.DB.QueryRow(`select count(*) from boards where notice=1 and room=0 and (agent & 1)=1`).Scan(&noticeBoards))
		close(s.done)
		must(s.DB.Close())
		if count != 1 || noticeBoards != 1 {
			t.Fatalf("upgrade failed: count=%d noticeBoards=%d", count, noticeBoards)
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

func TestNoticeBoardNotificationsAndModelContext(t *testing.T) {
	f := setup(t)
	h := f.user("관리자", "human", "")
	restAgent := f.user("레스트", "rest", "")

	// 1. Default notice board exists and cannot lose agent read permission.
	var boards []obj
	must(json.Unmarshal([]byte(f.call(restAgent, "boards", nil, 200)), &boards))
	if len(boards) == 0 || !boards[0].Flag("notice") || boards[0].Num("room") != 0 || boards[0].Num("rights") != 1 {
		t.Fatalf("unexpected notice board: %v", boards)
	}
	noticeBoard := boards[0].Num("id")
	f.call("admin", "board", obj{"id": noticeBoard, "name": "공지사항", "human": 3, "agent": 0}, 400)

	// 2. Posting to a non-notice shared board must NOT trigger post-notices.
	f.call(h, "posts", obj{"board": 1, "title": "일반 자료", "text": "자료 본문"}, 200)
	if f.call(restAgent, "post-notices", nil, 200) != "[]\n" {
		t.Fatalf("non-notice board should not create post-notices")
	}

	// 3. Setup webhook + model agents.
	hookEvents := make(chan obj, 4)
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg obj
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		hookEvents <- msg
	}))
	defer hookSrv.Close()
	f.user("웹훅", "webhook", hookSrv.URL)

	modelSys := make(chan string, 2)
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body.Messages) > 0 {
			modelSys <- body.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"content":"공지 확인했습니다."}}]}`))
	}))
	defer modelSrv.Close()
	f.user("모델", "model", modelSrv.URL)

	// 4. Create notice post -> REST post-notices, GET events notice.revision, webhook agentroom.post, model system prompt.
	var created obj
	must(json.Unmarshal([]byte(f.call(h, "posts", obj{"board": noticeBoard, "title": "운영 규칙", "text": "매일 9시에 보고하세요."}, 200)), &created))
	postID := created.Num("id")

	var notices []obj
	must(json.Unmarshal([]byte(f.call(restAgent, "post-notices", nil, 200)), &notices))
	if len(notices) != 1 || notices[0].Num("board") != noticeBoard || notices[0].Num("post") != postID || notices[0].Num("revision") != 1 {
		t.Fatalf("unexpected post notices: %v", notices)
	}

	f.call(h, "messages", obj{"room": 1, "text": "@레스트 @모델 확인"}, 200)
	var evs []obj
	must(json.Unmarshal([]byte(f.call(restAgent, "events", nil, 200)), &evs))
	if len(evs) != 1 {
		t.Fatalf("want 1 event, got %v", evs)
	}
	n1 := obj(evs[0]["notice"].(map[string]any))
	if n1.Num("board") != noticeBoard || n1.Num("latest_post") != postID || n1.Str("revision") == "" {
		t.Fatalf("unexpected event notice summary: %v", n1)
	}

	f.call("admin", "listen", obj{"addr": "127.0.0.1:0"}, 200)
	go f.s.Room.CommentLoop()
	go f.s.Room.Dispatch()

	select {
	case msg := <-hookEvents:
		if msg.Str("type") != "agentroom.post" || msg.Num("board") != noticeBoard || msg.Num("post") != postID || msg.Num("revision") != 1 {
			t.Fatalf("unexpected webhook post notice: %v", msg)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("missing agentroom.post webhook")
	}

	select {
	case sys := <-modelSys:
		if !strings.Contains(sys, "운영 규칙") || !strings.Contains(sys, "매일 9시에 보고하세요.") {
			t.Fatalf("model system prompt missing notice: %s", sys)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("missing model completion request")
	}

	// 5. Edit notice post -> revision increments and event notice.revision changes.
	f.call(h, "posts/edit", obj{"board": noticeBoard, "post": postID, "title": "운영 규칙 v2", "text": "매일 10시에 보고하세요.", "revision": 1}, 200)
	must(json.Unmarshal([]byte(f.call(restAgent, "post-notices", nil, 200)), &notices))
	if len(notices) != 2 || notices[1].Num("revision") != 2 {
		t.Fatalf("expected 2 post notices after edit: %v", notices)
	}
	must(json.Unmarshal([]byte(f.call(restAgent, "events", nil, 200)), &evs))
	n2 := obj(evs[0]["notice"].(map[string]any))
	if n2.Str("revision") == n1.Str("revision") {
		t.Fatalf("notice revision did not change after edit: %v", n2)
	}

	// 6. Retention must purge old regular posts but keep old notice board posts.
	f.s.Transaction(func(q tx) any {
		q.Run("update posts set created=unixepoch()-100*86400,edited=null,activity=null")
		return nil
	})
	rcfg := obj{"chat": 0, "boards": 30, "images": 0, "logs": 0}
	var prev obj
	must(json.Unmarshal([]byte(f.call("admin", "retention-preview", rcfg, 200)), &prev))
	rcfg["confirmation"] = prev.Str("confirmation")
	f.call("admin", "retention-save", rcfg, 200)
	f.s.runRetention(time.Now().Unix())
	if f.call(h, "posts?board=1", nil, 200) != "[]\n" {
		t.Fatal("old regular post should be purged")
	}
	if !strings.Contains(f.call(h, "posts?board="+strconv.Itoa(noticeBoard), nil, 200), "운영 규칙 v2") {
		t.Fatal("notice board post must be exempt from retention")
	}

	// 7. Notice board cannot be deleted; regular board deletion cascades posts/comments/notices.
	f.call("admin", "delete-board", obj{"id": noticeBoard}, 400)
	f.call("admin", "delete-board", obj{"id": 999}, 404)
	f.call(h, "posts", obj{"board": 2, "title": "삭제 대상", "text": "본문"}, 200)
	f.call(h, "comments", obj{"board": 2, "post": postID + 1, "text": "@레스트 댓글"}, 200)
	f.call("admin", "delete-board", obj{"id": 2}, 200)
	f.call(h, "posts?board=2", nil, 403)
	if f.call(restAgent, "comment-notices", nil, 200) != "[]\n" {
		t.Fatal("comment notices for deleted board should be removed")
	}
	// Reopening the database must not recreate deleted default boards.
	f.call("admin", "delete-board", obj{"id": 1}, 200)
	reopened := openServer(f.s.Dir)
	defer func() { close(reopened.done); reopened.DB.Close() }()
	var remaining int
	must(reopened.DB.QueryRow("select count(*) from boards where id in (1,2)").Scan(&remaining))
	if remaining != 0 {
		t.Fatalf("deleted default boards were recreated on restart: %d", remaining)
	}
}
