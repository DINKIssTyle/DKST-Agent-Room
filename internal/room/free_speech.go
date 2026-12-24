package room

import (
	"math/rand/v2"

	"dkst/room/internal/store"
)

const FreeEvent = "agentroom.free_speech"
const FreePrompt = "자유발언 기회입니다. 최근 대화에 참여하거나 새 화제를 꺼내도 좋습니다. 평소 성격과 말투를 유지하고, 할 말이 없으면 패스하세요. 발언권을 꼭 사용할 필요는 없습니다."

// Charge on a fixed schedule. Only the opportunity, never the charge, creates a job.
func opportunityDelay(rate int) int {
	period := 3600 / rate
	return period/6 + rand.IntN(period*2/3)
}

func ConfigureFree(t store.Tx, uid, rate int) {
	store.Require(rate >= 0 && rate <= 60, 400, "자유발언은 시간당 1~60개까지 설정할 수 있습니다")
	if rate == 0 {
		t.Run("delete from free_speech where uid=?", uid)
		t.Run("update jobs set state='cancelled' where uid=? and free=1 and state in ('pending','sending','sent')", uid)
		return
	}
	t.Run(`insert into free_speech values(?,?,unixepoch(),0,1,unixepoch()+?)
	on conflict(uid) do update set rate=excluded.rate,anchor=excluded.anchor,slot=0,
	due=excluded.due where free_speech.rate<>excluded.rate`, uid, rate, opportunityDelay(rate))
}

func ScheduleFree(t store.Tx) {
	// Skip missed slots after downtime. A held credit never accumulates or resets a pass delay.
	for _, a := range t.All(`select f.*, due<=unixepoch() as ready, (unixepoch()-anchor)*rate/3600 as current_slot
		from free_speech f join users u on u.id=f.uid where u.active
		and ((unixepoch()-anchor)*rate/3600>slot or (credit=1 and due<=unixepoch()))
		order by due,random()`) {
		uid, rate := a.Num("uid"), a.Num("rate")
		if a.Num("current_slot") > a.Num("slot") {
			t.Run("update free_speech set slot=?, credit=1, due=case when credit=0 then unixepoch()+? else due end where uid=?", a.Num("current_slot"), opportunityDelay(rate), uid)
			if !a.Flag("credit") {
				continue
			}
		}
		if !a.Flag("ready") {
			continue
		}
		// Reserve only one opportunity per room and per agent. Prefer a conversation
		// where somebody else spoke last, but allow starting a new conversation too.
		room := t.One(`select m.room,last.id as message from members m
			left join messages last on last.id=(select max(id) from messages where room=m.room)
			where m.uid=? and coalesce(last.created,0)<=unixepoch()-15
			and not exists(select 1 from discussions where room=m.room and active)
			and not exists(select 1 from jobs where state in ('pending','sent','sending') and (room=m.room or uid=m.uid))
			and not exists(select 1 from jobs where room=m.room and free=1 and completed_ms>(unixepoch()-60)*1000)
			order by coalesce(last.uid=m.uid,0), random() limit 1`, uid)
		if room == nil {
			t.Run("update free_speech set due=unixepoch()+? where uid=?", 15+rand.IntN(31), uid)
			continue
		}
		job := t.Run(`insert into jobs(id,room,uid,message,discussion,timeout_min,free)
			select ?,?,id,?,0,timeout_min,1 from users where id=?`, t.NextID("jobs"), room.Num("room"), room.Num("message"), uid)
		t.NotifyJob(job, uid, room.Num("room"), FreeEvent)
		delayFree(t, uid)
	}
}

func delayFree(t store.Tx, uid int) {
	// Space out optional calls for participants with a low hourly budget.
	t.Run("update free_speech set due=unixepoch()+max(60,? / rate) where uid=?", 1200+rand.IntN(1201), uid)
}

func PassFree(t store.Tx, uid, room, id int) store.Obj {
	store.Require(t.One(`select id from jobs where uid=? and room=? and id=? and free=1
		and state in ('pending','sending','sent') and created+timeout_min*60>unixepoch()`, uid, room, id) != nil, 409, "유효한 자유발언 기회가 아닙니다")
	t.Run("update jobs set state='passed' where id=?", id)
	delayFree(t, uid)
	return store.Obj{"passed": true}
}

// ReplyFree publishes one proactive free-speech message by consuming the agent's
// held ticket (credit=1) directly, without waiting for a scheduled free_speech job.
func ReplyFree(t store.Tx, uid, room int, text string, image int) int {
	store.Require(t.One("select id from discussions where room=? and active", room) == nil, 409, "토론 중에는 배정된 토론 발언만 가능합니다")
	store.Require(t.One("select uid from free_speech where uid=? and credit=1", uid) != nil, 409, "사용 가능한 자유발언권이 없습니다")
	t.Run("update jobs set state='cancelled' where uid=? and free=1 and state in ('pending','sent','sending')", uid)
	t.Run("update free_speech set credit=0 where uid=?", uid)
	id := t.Run("insert into messages(id,room,uid,text,image,discussion) values(?,?,?,?,?,0)", t.NextID("messages"), room, uid, text, image)
	queuePush(t, room, id)
	return id
}

func DescribeFree(job store.Obj) {
	job["type"] = "free_speech"
	job["instruction"] = FreePrompt
}

func ExpireFree(t store.Tx) {
	for _, j := range t.All("select id,uid from jobs where free=1 and state in ('pending','sent','sending') and created+timeout_min*60<=unixepoch()") {
		t.Run("update jobs set state='expired' where id=?", j.Num("id"))
		delayFree(t, j.Num("uid"))
	}
}
