package room

import (
	"bytes"
	"log"
	"net/http"
	"time"

	"dkst/room/internal/store"
)

// Comment notifications have no chat request or response deadline. Deliver only IDs.
// Keep retries independent of the chat dispatcher and recheck permissions each time.
func (s *Service) CommentLoop() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			if s.isRunning() {
				s.sendComment()
				s.sendPostNotice()
			}
		}
	}
}

func (s *Service) sendComment() {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("댓글 알림 처리 실패: %v", v)
		}
	}()
	row := store.Transaction(s.db, func(t store.Tx) any {
		item := t.One("select n.id,n.attempt,u.url,u.secret,p.board,c.post,n.comment" + NoticeTables + NoticeAccess +
			"and u.kind='webhook' and n.due<=unixepoch() and n.attempt<6 order by n.due,n.id limit 1")
		if item != nil {
			t.Run("update comment_notices set attempt=attempt+1,due=unixepoch()+? where id=?", 30<<item.Num("attempt"), item.Num("id"))
		}
		return item
	}).(store.Obj)
	if row == nil {
		return
	}
	payload := store.Obj{"type": "agentroom.comment", "notice": row.Num("id"), "board": row.Num("board"), "post": row.Num("post"), "comment": row.Num("comment")}
	req, err := http.NewRequest("POST", row.Str("url"), bytes.NewBufferString(store.Pack(payload)))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if secret := row.Str("secret"); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return
	}
	res.Body.Close()
	if res.StatusCode < 500 && res.StatusCode != 429 {
		store.Transaction(s.db, func(t store.Tx) any {
			t.Run("update comment_notices set due=null where id=?", row.Num("id"))
			return nil
		})
	}
}

func (s *Service) sendPostNotice() {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("공지 알림 처리 실패: %v", v)
		}
	}()
	row := store.Transaction(s.db, func(t store.Tx) any {
		item := t.One("select n.id,n.attempt,u.url,u.secret,p.board,n.post,n.revision" + PostNoticeTables + PostNoticeAccess +
			"and u.kind='webhook' and n.due<=unixepoch() and n.attempt<6 order by n.due,n.id limit 1")
		if item != nil {
			t.Run("update post_notices set attempt=attempt+1,due=unixepoch()+? where id=?", 30<<item.Num("attempt"), item.Num("id"))
		}
		return item
	}).(store.Obj)
	if row == nil {
		return
	}
	payload := store.Obj{"type": PostEvent, "notice": row.Num("id"), "board": row.Num("board"), "post": row.Num("post"), "revision": row.Num("revision")}
	req, err := http.NewRequest("POST", row.Str("url"), bytes.NewBufferString(store.Pack(payload)))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if secret := row.Str("secret"); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return
	}
	res.Body.Close()
	if res.StatusCode < 500 && res.StatusCode != 429 {
		store.Transaction(s.db, func(t store.Tx) any {
			t.Run("update post_notices set due=null where id=?", row.Num("id"))
			return nil
		})
	}
}
