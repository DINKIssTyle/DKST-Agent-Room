package room

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tiktoken-go/tokenizer"

	"dkst/room/internal/store"
)

func (s *Service) Dispatch() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	slots := make(chan struct{}, 4)
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			if !s.isRunning() {
				continue
			}
			func() {
				defer func() {
					if recover() != nil {
						return
					}
				}()
				job := store.Transaction(s.db, func(t store.Tx) any {
					ExpireFree(t)
					t.Run("update discussions set active=0 where id in (select discussion from jobs where state in ('pending','sent','sending') and created+timeout_min*60<=unixepoch())")
					t.Run("update jobs set state='failed',error=timeout_min||'분간 응답 없음',failed_at=unixepoch() where state in ('pending','sent','sending') and created+timeout_min*60<=unixepoch()")
					ScheduleFree(t)
					if len(slots) == cap(slots) {
						return store.Obj(nil)
					}
					j := t.One("select j.* from jobs j join users u on u.id=j.uid where state='pending' and u.kind in ('model','webhook') and active order by j.free is 1,j.id limit 1")
					if j != nil {
						t.Run("update jobs set state='sending' where id=?", j.Num("id"))
					}
					return j
				}).(store.Obj)
				if job != nil {
					slots <- struct{}{}
					go func() { defer func() { <-slots }(); s.Deliver(job) }()
				}
			}()
		}
	}
}

func (s *Service) Deliver(j store.Obj) {
	id := j.Num("id")
	defer func() {
		if v := recover(); v != nil {
			defer func() { recover() }()
			reason := "연결 또는 응답 형식 오류"
			if f, ok := v.(store.Failure); ok {
				reason = f.Msg
			}
			store.Transaction(s.db, func(t store.Tx) any { CancelJobs(t, "id=?", id, reason); return nil })
		}
	}()
	var endpoint, key string
	var payload any
	var model bool
	store.Transaction(s.db, func(t store.Tx) any {
		ev := t.One(eventSQL+"where j.id=? and j.state='sending'", id)
		store.Require(ev != nil, 409, "취소됨")
		agent := t.One("select * from users where id=?", j.Num("uid"))
		endpoint, key = agent.Str("url"), agent.Str("secret")
		model = agent.Str("kind") == "model"
		if ev.Flag("free") {
			DescribeFree(ev)
		}
		if ev.Flag("can_finish") {
			ev["instruction"] = leaderInstruction
		}
		if !model {
			if notice := NoticeSummary(t); notice != nil {
				ev["notice"] = notice
			}
			payload = ev
			return nil
		}
		endpoint = strings.TrimSuffix(endpoint, "/") + "/chat/completions"
		payload = completion(t, agent, ev)
		return nil
	})
	req, e := http.NewRequest("POST", endpoint, bytes.NewBufferString(store.Pack(payload)))
	store.Must(e)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	timeout := time.Until(time.Unix(int64(j.Num("created")+60*j.Num("timeout_min")), 0))
	store.Require(timeout > 0, 409, "응답 시간 초과")
	client := http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	store.Must(e)
	defer res.Body.Close()
	store.Require(res.StatusCode >= 200 && res.StatusCode < 300, 502, fmt.Sprintf("HTTP %d", res.StatusCode))
	var text string
	if model {
		var out struct {
			Choices []struct{ Message struct{ Content string } }
		}
		store.Must(json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&out))
		store.Require(len(out.Choices) > 0, 502, "빈 응답")
		text = strings.TrimSpace(out.Choices[0].Message.Content)
		store.Require(text != "" && len(text) <= 128000, 502, "응답 길이 오류")
	}
	store.Transaction(s.db, func(t store.Tx) any {
		if t.One("select id from jobs where id=? and state='sending'", id) == nil {
			return nil
		}
		if model {
			if j.Flag("free") && strings.EqualFold(text, "PASS") {
				PassFree(t, j.Num("uid"), j.Num("room"), id)
			} else {
				Reply(t, j, text, 0)
			}
		} else {
			t.Run("update jobs set state='sent',fetched_at=coalesce(fetched_at,unixepoch()) where id=?", id)
		}
		return nil
	})
}

var codec, codecErr = tokenizer.Get(tokenizer.O200kBase)

func completion(t store.Tx, a, event store.Obj) store.Obj {
	store.Must(codecErr)
	sys := "당신은 " + a.Str("name") + "입니다. " + a.Str("prompt")
	if event.Flag("free") {
		sys += "\n" + FreePrompt + " 패스하려면 PASS만 출력하세요."
	} else if event.Flag("can_finish") {
		sys += "\n" + leaderInstruction
	} else if a.Flag("leader") {
		sys += "\n당신은 팀장 권한이 있어 필요할 때 @이름으로 다른 에이전트에게 작업을 요청할 수 있습니다."
	}
	if event.Str("topic") != "" {
		sys += "\n현재 토론 주제: " + event.Str("topic")
		if details := event.Str("details"); details != "" {
			sys += "\n토론 내용: " + details
		}
	}
	if notices := noticeContext(t, min(a.Num("budget")/4, 2048)); notices != "" {
		sys += "\n" + notices
	}
	n, e := codec.Count(sys)
	store.Must(e)
	left := a.Num("budget") - n - 12
	const choice = "자유발언 또는 PASS"
	if event.Flag("free") {
		cost, err := codec.Count(choice)
		store.Must(err)
		left -= cost + 6
	}
	history := []store.Obj{}
	for _, m := range t.All(timeline+"where room=? and m.id<=? order by m.id desc limit ?", event.Num("room"), event.Num("message"), a.Num("history")+1) {
		text := m.Str("name") + ": " + m.Str("text")
		if event.Str("details") != "" && m.Num("discussion") == event.Num("discussion") && m.Str("kind") == "human" && strings.HasPrefix(m.Str("text"), "토론 · ") {
			text = m.Str("name") + ": 토론 시작"
		}
		if likes, dislikes, _, _ := reactionSummary(t, m.Num("id"), 0); likes > 0 || dislikes > 0 {
			parts := []string{}
			if likes > 0 {
				parts = append(parts, fmt.Sprintf("좋아요 %d", likes))
			}
			if dislikes > 0 {
				parts = append(parts, fmt.Sprintf("싫어요 %d", dislikes))
			}
			text += " [반응: " + strings.Join(parts, ", ") + "]"
		}
		count, e := codec.Count(text)
		store.Must(e)
		img := m.Num("image") > 0 && a.Flag("vision")
		if img {
			count += 1024
		}
		left -= count + 6
		if left < 0 {
			break
		}
		entry := store.Obj{"role": "user", "content": text}
		if m.Num("uid") == a.Num("id") {
			entry["role"] = "assistant"
		}
		if img {
			data := t.One("select data from images where id=? and room=?", m.Num("image"), event.Num("room"))
			entry["content"] = []store.Obj{{"type": "text", "text": text}, {"type": "image_url", "image_url": store.Obj{"url": data.Str("data")}}}
		}
		history = append(history, entry)
	}
	store.Require((event.Flag("free") && left >= 0) || len(history) > 0, 400, "입력 토큰 한도 초과")
	messages := []store.Obj{{"role": "system", "content": sys}}
	for i := len(history) - 1; i >= 0; i-- {
		messages = append(messages, history[i])
	}
	if event.Flag("free") {
		messages = append(messages, store.Obj{"role": "user", "content": choice})
	}
	return store.Obj{"model": a.Str("model"), "messages": messages, "stream": false}
}

func noticeContext(t store.Tx, maxTokens int) string {
	if maxTokens < 64 {
		return ""
	}
	posts := t.All(`select p.title,p.text from posts p join boards b on b.id=p.board
		where b.notice=1 and (b.agent & 1)=1 order by p.id desc limit 10`)
	if len(posts) == 0 {
		return ""
	}
	header := "[운영 공지사항 - 참고 자료]"
	used, err := codec.Count(header)
	store.Must(err)
	if used >= maxTokens {
		return ""
	}
	var out []string
	out = append(out, header)
	for _, p := range posts {
		entry := "- " + strings.TrimSpace(p.Str("title")) + "\n" + strings.TrimSpace(p.Str("text"))
		c, err := codec.Count(entry)
		store.Must(err)
		if used+c+2 > maxTokens {
			break
		}
		out = append(out, entry)
		used += c + 2
	}
	if len(out) == 1 {
		return ""
	}
	return strings.Join(out, "\n")
}
