package room

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"dkst/room/internal/speech"
	"dkst/room/internal/store"
)

const RequestedEvent = "agentroom.requested"

type Service struct {
	db        *sql.DB
	done      <-chan struct{}
	isRunning func() bool
	speech    *speech.Manager
	logReader func(store.Tx, store.Obj, store.Obj) store.Obj
	Polling   PollTracker
}

func New(db *sql.DB, done <-chan struct{}, isRunning func() bool, sp *speech.Manager) *Service {
	return &Service{
		db:        db,
		done:      done,
		isRunning: isRunning,
		speech:    sp,
	}
}

func (s *Service) SetLogReader(fn func(store.Tx, store.Obj, store.Obj) store.Obj) {
	s.logReader = fn
}

var mention = regexp.MustCompile(`(?:^|[[:space:]\p{Zs}])@[ \t\p{Zs}]*([가-힣a-zA-Z0-9_.-]+)`)

// Unknown aliases still count as explicit targets. A typo must not call the whole room.
func ChatTargets(text string) (map[string]bool, bool) {
	targets := map[string]bool{}
	for _, m := range mention.FindAllStringSubmatch(text, -1) {
		targets[strings.ToLower(strings.TrimRight(m[1], "."))] = true
	}
	return targets, targets["전체"]
}

func CancelJobs(t store.Tx, where string, id int, why string) {
	t.Run("update discussions set active=0 where id in(select discussion from jobs where state in ('pending','sending','sent') and "+where+")", id)
	t.Run("update jobs set state='failed',error=?,failed_at=unixepoch() where state in ('pending','sending','sent') and "+where, why, id)
}

// Freeze the estimate at assignment, including for jobs waiting behind another reply.
func ResponseEstimate(t store.Tx, uid int) int {
	samples := t.All(`select completed_ms-started_ms as ms from jobs
	where uid=? and state='done' and started_ms is not null and completed_ms>=started_ms
	order by completed_ms desc,id desc limit 10`, uid)
	if len(samples) < 3 {
		return 0
	}
	times := make([]int, len(samples))
	for i, row := range samples {
		times[i] = row.Num("ms")
	}
	slices.Sort(times)
	n := len(times)
	return (times[(n-1)/2] + times[n/2]) / 2
}

// Only expose the oldest live assignment per agent, without message or job contents.
func Turns(t store.Tx, room int) []store.Obj {
	return t.All(`select j.uid,j.started_ms,j.estimate_ms from jobs j join (
		select uid,min(id) as oldest from jobs where free is not 1 and room=? and state in ('pending','sent','sending')
		and created+timeout_min*60>unixepoch() group by uid
	) live on j.id=live.oldest join members m on m.uid=j.uid and m.room=j.room
	join users u on u.id=j.uid where u.active and u.kind!='human' order by j.uid`, room)
}

func Queue(t store.Tx, room, uid, mid, d int) {
	store.Require(t.Member(room, uid) && t.One("select id from users where id=? and active and kind!='human'", uid) != nil, 400, "참여 가능한 에이전트를 선택하세요")
	estimate := ResponseEstimate(t, uid)
	job := t.Run("insert into jobs(id,room,uid,message,discussion,timeout_min,started_ms,estimate_ms) select ?,?,?,?,?,timeout_min,?,? from users where id=?", t.NextID("jobs"), room, uid, mid, d, time.Now().UnixMilli(), estimate, uid)
	t.Run("update jobs set state='cancelled' where free=1 and state in ('pending','sent','sending') and (room=? or uid=?)", room, uid)
	t.NotifyJob(job, uid, room, RequestedEvent)
}

const endMarker = "[토론 종료]"
const minDiscussionRounds = 2
const leaderInstruction = "충분한 논의 끝에 참여자들이 합의하거나 결론에 도달했다면 결론을 정리한 뒤 마지막 줄에 [토론 종료]를 단독으로 적으세요. 논의가 더 필요하면 표시 없이 답하세요."

func roomLeader(t store.Tx, room, uid int) bool {
	return t.One("select id from users join members on uid=id where room=? and id=? and active and leader and kind!='human'", room, uid) != nil
}

func discussionAgents(raw string) []int {
	var a []int
	store.Must(json.Unmarshal([]byte(raw), &a))
	return a
}

func shuffleDiscussionOthers(leaders, others, humans, prev []int) {
	if len(others) < 2 {
		return
	}
	sameAsPrev := func() bool {
		if len(prev) != len(leaders)+len(others)+len(humans) {
			return false
		}
		for i, id := range leaders {
			if prev[i] != id {
				return false
			}
		}
		for i, id := range others {
			if prev[len(leaders)+i] != id {
				return false
			}
		}
		for i, id := range humans {
			if prev[len(leaders)+len(others)+i] != id {
				return false
			}
		}
		return true
	}
	for range 8 {
		rand.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })
		if !sameAsPrev() {
			return
		}
	}
	// Guarantee a different order when random shuffles happen to match the previous discussion.
	first := others[0]
	copy(others, others[1:])
	others[len(others)-1] = first
}

func advanceDiscussion(t store.Tx, disc store.Obj, room, mid int, finish bool) {
	d := disc.Num("id")
	n := disc.Num("count") + 1
	more := !finish && n < disc.Num("cap")
	if !more {
		t.Run("update discussions set count=?,active=0,waiting=0 where id=?", n, d)
		return
	}
	a := discussionAgents(disc.Str("agents"))
	next := a[n%len(a)]
	u := t.One("select kind from users join members on uid=id where room=? and id=? and active", room, next)
	if u == nil {
		t.Run("update discussions set count=?,active=0,waiting=0 where id=?", n, d)
		return
	}
	if u.Str("kind") == "human" {
		t.Run("update discussions set count=?,active=1,waiting=? where id=?", n, next, d)
		return
	}
	t.Run("update discussions set count=?,active=1,waiting=0 where id=?", n, d)
	Queue(t, room, next, mid, d)
}

func discussionCanFinish(disc store.Obj) bool {
	if disc == nil || !disc.Flag("active") {
		return false
	}
	a := discussionAgents(disc.Str("agents"))
	return len(a) > 0 && disc.Num("count") >= minDiscussionRounds*len(a)
}

func Reply(t store.Tx, job store.Obj, text string, image int) int {
	store.Require(job != nil && t.One("select id from jobs where id=? and state in ('pending','sending','sent') and created+timeout_min*60>unixepoch()", job.Num("id")) != nil, 409, "이미 처리되었거나 만료·취소된 요청입니다")
	d, room, uid := job.Num("discussion"), job.Num("room"), job.Num("uid")
	// Recheck on publication, including replies from already dispatched clients.
	var disc store.Obj
	finish := false
	if d == 0 {
		store.Require(t.One("select id from discussions where room=? and active", room) == nil, 409, "토론 중에는 배정된 토론 발언만 가능합니다")
	} else {
		disc = t.One("select * from discussions where id=? and active", d)
		store.Require(disc != nil, 409, "토론 종료")
		if pos := strings.LastIndex(text, "\n"); pos > 0 && strings.TrimSpace(text[pos+1:]) == endMarker && roomLeader(t, room, uid) && discussionCanFinish(disc) {
			text = strings.TrimSpace(text[:pos])
			finish = true
		}
	}
	id := t.Run("insert into messages(id,room,uid,text,image,discussion) values(?,?,?,?,?,?)", t.NextID("messages"), room, uid, text, image, d)
	queuePush(t, room, id)
	t.Run("update jobs set state='done',completed_ms=? where id=?", time.Now().UnixMilli(), job.Num("id"))
	if job.Flag("free") {
		t.Run("update free_speech set credit=0 where uid=?", uid)
		return id
	}
	if d > 0 {
		advanceDiscussion(t, disc, room, id, finish)
	} else if strings.Contains(text, "@") {
		sender := t.One("select leader from users where id=?", uid)
		if sender != nil && sender.Flag("leader") {
			recent := t.All("select u.kind from messages m join users u on u.id=m.uid where m.room=? and m.id<? order by m.id desc limit 3", room, id)
			looped := len(recent) == 3
			for _, m := range recent {
				if m.Str("kind") == "human" {
					looped = false
					break
				}
			}
			if !looped {
				targets, _ := ChatTargets(text)
				if targets["전체"] || len(targets) > 0 {
					for _, a := range t.All("select id,name from users join members on id=uid where room=? and kind!='human' and active", room) {
						if a.Num("id") != uid && (targets["전체"] || targets[strings.ToLower(a.Str("name"))]) {
							Queue(t, room, a.Num("id"), id, 0)
						}
					}
				}
			}
		}
	}
	return id
}

const timeline = "select m.*,u.name,u.kind,u.leader,(select version from avatars where uid=u.id) as avatar from messages m join users u on m.uid=u.id "
const eventSQL = "select j.id,j.free,j.room,j.message,j.discussion,j.created+j.timeout_min*60-unixepoch() as remaining,m.text,m.image,u.name,d.topic,d.details,case when j.discussion>0 and d.active and json_array_length(d.agents)>0 and d.count>=2*json_array_length(d.agents) then (select leader from users where id=j.uid) else 0 end as can_finish from jobs j left join messages m on j.message=m.id left join users u on u.id=m.uid left join discussions d on j.discussion=d.id "

func agentReadWatermark(t store.Tx, room int) int {
	row := t.One(`select max(v) as high from (
		select coalesce(max(last_msg),0) as v from agent_reads where room=?
		union all
		select coalesce(max(message),0) as v from jobs where room=? and message>0 and (state in ('sending','sent','done') or fetched_at is not null)
	)`, room, room)
	return row.Num("high")
}

func agentSeenMessage(t store.Tx, room, msgID int) bool {
	if t.One("select 1 from agent_reads where room=? and last_msg>=? limit 1", room, msgID) != nil {
		return true
	}
	if t.One("select 1 from jobs where room=? and message=? and (state in ('sending','sent','done') or fetched_at is not null) limit 1", room, msgID) != nil {
		return true
	}
	if t.One("select 1 from messages m join users u on u.id=m.uid where m.room=? and m.id>? and u.kind!='human' limit 1", room, msgID) != nil {
		return true
	}
	return false
}

func reactionSummary(t store.Tx, msgID, uid int) (int, int, string, []store.Obj) {
	rows := t.All("select r.uid,u.name,r.reaction from message_reactions r join users u on u.id=r.uid where r.message=? order by r.updated,r.uid", msgID)
	likes, dislikes := 0, 0
	mine := ""
	for _, r := range rows {
		switch r.Str("reaction") {
		case "like":
			likes++
		case "dislike":
			dislikes++
		}
		if r.Num("uid") == uid {
			mine = r.Str("reaction")
		}
	}
	return likes, dislikes, mine, rows
}

func enrichMessages(t store.Tx, room, uid int, human bool, msgs []store.Obj) []store.Obj {
	if len(msgs) == 0 {
		return msgs
	}
	if !human {
		maxID := 0
		for _, m := range msgs {
			if id := m.Num("id"); id > maxID {
				maxID = id
			}
		}
		if maxID > 0 {
			t.Run("insert into agent_reads(room,uid,last_msg) values(?,?,?) on conflict(room,uid) do update set last_msg=max(last_msg,excluded.last_msg)", room, uid, maxID)
		}
	}
	for _, m := range msgs {
		id := m.Num("id")
		likes, dislikes, mine, rows := reactionSummary(t, id, uid)
		m["likes"] = likes
		m["dislikes"] = dislikes
		if mine != "" {
			m["my_reaction"] = mine
		}
		if len(rows) > 0 {
			m["reactions"] = rows
		}
		if human && m.Num("uid") == uid {
			m["deletable"] = !agentSeenMessage(t, room, id)
		}
	}
	return msgs
}

func (s *Service) API(t store.Tx, u store.Obj, path string, in store.Obj) any {
	uid, r := u.Num("id"), in.Num("room")
	human := u.Str("kind") == "human"
	rights := "agent"
	if human {
		rights = "human"
	}
	switch path {
	case "POST push":
		store.Require(human, 403, "사용자 전용")
		return pushSettings(t, uid, in)
	case "GET me":
		if a := t.One("select version from avatars where uid=?", uid); a != nil {
			u["avatar"] = a.Str("version")
		}
		return u
	case "GET avatars":
		// Only expose images to the owner, fellow room participants or readers of the author's posts.
		a := t.One(`select data from avatars a where version=? and (a.uid=? or exists(
			select 1 from members x join members y on y.room=x.room where x.uid=? and y.uid=a.uid
		) or exists(select 1 from posts p join boards b on p.board=b.id where p.uid=a.uid
			and (b.`+rights+` & 1)=1 and (b.room=0 or b.room in(select room from members where uid=?))))`, in.Str("version"), uid, uid, uid)
		store.Require(a != nil, 404, "아바타 없음")
		return a
	case "GET rooms":
		return t.All("select r.* from rooms r join members m on m.room=r.id where m.uid=?", uid)
	case "GET events":
		events := t.All(eventSQL+"where j.uid=? and j.created+j.timeout_min*60>unixepoch() and j.state in ('pending','sent','sending') order by j.id limit 100", uid)
		notice := NoticeSummary(t)
		for _, job := range events {
			t.Run("update jobs set fetched_at=unixepoch() where id=? and fetched_at is null", job.Num("id"))
			if job.Flag("free") {
				DescribeFree(job)
			} else if job.Flag("can_finish") {
				job["instruction"] = leaderInstruction
			} else if job.Num("discussion") == 0 {
				_, job["broadcast"] = ChatTargets(job.Str("text"))
			}
			if notice != nil {
				job["notice"] = notice
			}
		}
		if u.Str("kind") == "rest" || u.Str("kind") == "mcp" {
			s.Polling.Observe(uid, time.Now().UnixMilli())
		}
		return events
	case "GET boards":
		return t.All("select b.id,b.name,b.room,b.notice,b."+rights+" as rights,coalesce((select max(id) from posts where board=b.id),0) as latest_post,coalesce((select max(coalesce(edited,created)) from posts where board=b.id),0) as updated_at from boards b where b."+rights+">0 and (b.room=0 or b.room in(select room from members where uid=?)) order by b.notice desc,b.room,b.id", uid)
	case "GET posts", "POST posts", "POST posts/edit", "POST posts/delete", "GET comments", "POST comments", "POST comments/edit", "POST comments/delete":
		return Board(t, u, path, in, false)
	case "GET comment-notices":
		return Notices(t, uid, in.Num("after"), in.Flag("recent"))
	case "GET post-notices":
		return PostNotices(t, uid, in.Num("after"), in.Flag("recent"))
	case "GET server-logs":
		store.Require(!human && u.Flag("log_access"), 403, "서버 로그 조회 권한이 없습니다")
		store.Require(s.logReader != nil, 503, "서버 로그 조회를 사용할 수 없습니다")
		return s.logReader(t, u, in)
	case "POST stt":
		store.Require(human, 403, "사용자 전용")
		return s.speech.Audio("stt", in)
	}
	store.Require(t.Member(r, uid), 403, "채팅방 접근 불가")
	switch path {
	case "GET members":
		return t.All("select id,name,kind,voice,leader,(select version from avatars where uid=users.id) as avatar from users join members on uid=id where room=? and active", r)
	case "POST messages/search":
		query := strings.TrimSpace(in.Str("query"))
		store.Require(query != "" && len(query) <= 512, 400, "검색어를 확인하세요")
		before := in.Num("before")
		if before <= 0 {
			before = 1 << 53
		}
		// Yield the single database connection between batches, even for rare terms.
		bound := t.One("select id from messages where room=? and id<? order by id desc limit 1 offset 500", r, before)
		next := bound.Num("id")
		hits := t.All(`select m.id,m.created,u.name,
			substr(m.text,max(1,instr(lower(m.text),lower(?))-36),160) as excerpt
			from messages m join users u on u.id=m.uid
			where m.room=? and m.id<? and m.id>? and instr(lower(m.text),lower(?))>0
			order by m.id desc limit 26`, query, r, before, next, query)
		if len(hits) > 25 {
			hits = hits[:25]
			next = hits[24].Num("id")
		} else if next > 0 {
			next++ // Include the first unexamined row on the next request.
		}
		return store.Obj{"hits": hits, "before": next}
	case "GET messages":
		if center := in.Num("around"); center > 0 {
			left := t.All("select * from ("+timeline+"where room=? and m.id<=? order by m.id desc limit 50) order by id", r, center)
			store.Require(len(left) > 0 && left[len(left)-1].Num("id") == center, 404, "메시지를 찾을 수 없습니다")
			right := t.All(timeline+"where room=? and m.id>? order by m.id limit 50", r, center)
			return store.Obj{"messages": enrichMessages(t, r, uid, human, append(left, right...)), "older": len(left) == 50, "newer": len(right) == 50}
		}
		if in.Flag("forward") {
			return enrichMessages(t, r, uid, human, t.All(timeline+"where room=? and m.id>? order by m.id limit 100", r, in.Num("after")))
		}
		before := in.Num("before")
		if before == 0 {
			before = 1 << 53
		}
		return enrichMessages(t, r, uid, human, t.All("select * from ("+timeline+"where room=? and m.id<? and m.id>? order by m.id desc limit 100) order by id", r, before, in.Num("after")))
	case "POST messages/react":
		store.Require(human, 403, "사용자 전용")
		msgID := in.Num("message")
		reaction := strings.TrimSpace(in.Str("reaction"))
		store.Require(msgID > 0 && (reaction == "" || reaction == "like" || reaction == "dislike"), 400, "반응 설정 오류")
		m := t.One("select m.id,u.kind from messages m join users u on u.id=m.uid where m.id=? and m.room=?", msgID, r)
		store.Require(m != nil, 404, "메시지를 찾을 수 없습니다")
		store.Require(m.Str("kind") != "human", 400, "에이전트 메시지에만 반응할 수 있습니다")
		prev := t.One("select reaction from message_reactions where message=? and uid=?", msgID, uid)
		if reaction == "" || (prev != nil && prev.Str("reaction") == reaction) {
			t.Run("delete from message_reactions where message=? and uid=?", msgID, uid)
		} else {
			t.Run("insert into message_reactions(message,uid,reaction,updated) values(?,?,?,unixepoch()) on conflict(message,uid) do update set reaction=excluded.reaction,updated=unixepoch()", msgID, uid, reaction)
		}
		likes, dislikes, mine, rows := reactionSummary(t, msgID, uid)
		out := store.Obj{"id": msgID, "likes": likes, "dislikes": dislikes, "my_reaction": mine}
		if len(rows) > 0 {
			out["reactions"] = rows
		}
		return out
	case "POST messages/delete":
		store.Require(human, 403, "사용자 전용")
		msgID := in.Num("message")
		store.Require(msgID > 0, 400, "메시지 ID 필요")
		m := t.One("select id,uid,discussion from messages where id=? and room=?", msgID, r)
		store.Require(m != nil, 404, "메시지를 찾을 수 없습니다")
		store.Require(m.Num("uid") == uid, 403, "본인 메시지만 삭제할 수 있습니다")
		store.Require(!agentSeenMessage(t, r, msgID), 409, "에이전트가 이미 확인한 메시지는 삭제할 수 없습니다")
		t.Run("delete from mcp_outbox where job in (select id from jobs where message=? and state='pending')", msgID)
		t.Run("update jobs set state='cancelled' where message=? and state='pending'", msgID)
		t.Run("delete from push_queue where message=?", msgID)
		t.Run("delete from message_reactions where message=?", msgID)
		if d := m.Num("discussion"); d > 0 {
			t.Run("update discussions set active=0,waiting=0 where id=?", d)
		}
		t.Run("delete from messages where id=? and room=? and uid=?", msgID, r, uid)
		return store.Obj{"ok": true, "id": msgID}
	case "GET images":
		img := t.One("select data from images where id=? and room=?", in.Num("id"), r)
		store.Require(img != nil, 404, "이미지 없음")
		return img
	case "POST images":
		raw, e := base64.StdEncoding.DecodeString(in.Str("data"))
		store.Require(e == nil && len(raw) <= 8<<20, 400, "8MB 이하의 이미지 필요")
		cfg, _, e := image.DecodeConfig(bytes.NewReader(raw))
		store.Require(e == nil && int64(cfg.Width)*int64(cfg.Height) <= 32000000, 400, "PNG, JPEG, GIF 이미지를 확인하세요")
		data := "data:" + http.DetectContentType(raw) + ";base64," + in.Str("data")
		return store.Obj{"id": t.Run("insert into images(id,room,uid,data,uploaded) values(?,?,?,?,unixepoch())", t.NextID("images"), r, uid, data)}
	case "POST pass":
		store.Require(!human, 403, "에이전트 전용")
		return PassFree(t, uid, r, in.Num("request"))
	case "POST messages":
		text, img := strings.TrimSpace(in.Str("text")), in.Num("image")
		store.Require((text != "" || img > 0) && len(text) <= 32000, 400, "메시지 길이 오류")
		if img != 0 {
			store.Require(t.One("select id from images where room=? and uid=? and id=?", r, uid, img) != nil, 403, "첨부 불가")
		}
		if !human {
			if reqID := in.Num("request"); reqID > 0 {
				job := t.One("select * from jobs where uid=? and room=? and id=? and state in ('pending','sent','sending')", uid, r, reqID)
				return store.Obj{"id": Reply(t, job, text, img)}
			}
			return store.Obj{"id": ReplyFree(t, uid, r, text, img)}
		}
		disc := t.One("select * from discussions where room=? and active", r)
		if disc != nil && disc.Num("waiting") == uid {
			mid := t.Run("insert into messages(id,room,uid,text,image,discussion) values(?,?,?,?,?,?)", t.NextID("messages"), r, uid, text, img, disc.Num("id"))
			advanceDiscussion(t, disc, r, mid, false)
			return store.Obj{"id": mid}
		}
		mid := t.Run("insert into messages(id,room,uid,text,image,discussion) values(?,?,?,?,?,0)", t.NextID("messages"), r, uid, text, img)
		if disc != nil {
			return store.Obj{"id": mid}
		}
		targets, all := ChatTargets(text)
		for _, a := range t.All("select id,name from users join members on id=uid where room=? and kind!='human' and active", r) {
			if all || targets[strings.ToLower(a.Str("name"))] {
				Queue(t, r, a.Num("id"), mid, 0)
			}
		}
		return store.Obj{"id": mid}
	case "GET discussion":
		discussion := t.One("select * from discussions where room=? order by id desc limit 1", r)
		if human && in.Flag("turns") {
			now := time.Now().UnixMilli()
			tickets := t.All(`select f.uid from free_speech f join members m on m.uid=f.uid
				join users u on u.id=f.uid where m.room=? and u.active and f.credit=1`, r)
			return store.Obj{"discussion": discussion, "tickets": tickets, "turns": Turns(t, r), "polls": s.Polling.Predictions(t, r, now), "agent_read_id": agentReadWatermark(t, r), "now_ms": now}
		}
		return discussion
	case "POST finish-discussion":
		store.Require(roomLeader(t, r, uid), 403, "이 방의 팀장만 토론을 종료할 수 있습니다")
		d := in.Num("discussion")
		disc := t.One("select * from discussions where id=? and room=? and active", d, r)
		store.Require(disc != nil, 409, "이미 종료된 토론입니다")
		store.Require(discussionCanFinish(disc), 409, "모든 참여자가 최소 2회 이상 발언한 뒤에 토론을 종료할 수 있습니다")
		t.Run("update discussions set active=0,waiting=0 where id=?", d)
		t.Run("update jobs set state='cancelled' where discussion=? and state in ('pending','sent','sending')", d)
		return store.Obj{"ok": true}
	case "POST discussion":
		store.Require(human, 403, "사용자 전용")
		if in.Flag("stop") {
			CancelJobs(t, "room=? and discussion>0", r, "사용자 중단")
			t.Run("update discussions set active=0,waiting=0 where room=? and active", r)
			return store.Obj{"ok": true}
		}
		if in.Flag("pass") {
			disc := t.One("select * from discussions where room=? and active and waiting=?", r, uid)
			store.Require(disc != nil, 409, "현재 사용자 토론 차례가 아닙니다")
			mid := t.One("select coalesce(max(id),0) as id from messages where room=?", r).Num("id")
			advanceDiscussion(t, disc, r, mid, false)
			return store.Obj{"ok": true}
		}
		store.Require(t.One("select id from discussions where room=? and active", r) == nil, 409, "이미 진행 중입니다")
		a, topic, cap := store.IDs(in["agents"]), strings.TrimSpace(in.Str("topic")), in.Num("cap")
		store.Require(len(a) >= 2 && len(topic) > 0 && len(topic) <= 2048 && cap >= 1 && cap <= 500, 400, "주제와 참여자 2명 이상, 1~500회 필요")
		leaders, others, humans := make([]int, 0, len(a)), make([]int, 0, len(a)), make([]int, 0, len(a))
		for _, id := range a {
			member := t.One("select kind,leader from users join members on uid=id where room=? and id=? and active", r, id)
			store.Require(member != nil, 400, "참여자 확인 필요")
			if member.Str("kind") == "human" {
				humans = append(humans, id)
			} else if member.Flag("leader") {
				leaders = append(leaders, id)
			} else {
				others = append(others, id)
			}
		}
		store.Require(len(leaders)+len(others) >= 1, 400, "참여 에이전트를 1명 이상 선택하세요")
		if len(others) >= 2 {
			var prev []int
			if last := t.One("select agents from discussions where room=? order by id desc limit 1", r); last != nil {
				prev = discussionAgents(last.Str("agents"))
			}
			shuffleDiscussionOthers(leaders, others, humans, prev)
		}
		a = append(append(leaders, others...), humans...)
		details := strings.TrimSpace(in.Str("details"))
		intro := "토론 · " + topic
		if details != "" {
			intro += "\n\n" + details
		}
		store.Require(len(intro) <= 32000, 400, "토론 주제와 내용이 너무 깁니다")
		t.Run("update jobs set state='cancelled' where room=? and state in ('pending','sent','sending')", r)
		d := t.Run("insert into discussions(id,room,topic,details,agents,cap) values(?,?,?,?,?,?)", t.NextID("discussions"), r, topic, details, store.Pack(a), cap)
		mid := t.Run("insert into messages(id,room,uid,text,image,discussion) values(?,?,?,?,0,?)", t.NextID("messages"), r, uid, intro, d)
		Queue(t, r, a[0], mid, d)
		return store.Obj{"id": d}
	case "POST tts":
		msg := t.One("select text,voice from messages m join users u on u.id=m.uid where m.id=? and room=?", in.Num("id"), r)
		store.Require(msg != nil && human, 403, "음성 재생 불가")
		switch in.Str("quality") {
		case "s16", "mulaw":
			msg["quality"] = in.Str("quality")
		}
		return s.speech.Audio("tts", msg)
	}
	panic(store.Failure{Code: 404, Msg: "경로 없음"})
}
