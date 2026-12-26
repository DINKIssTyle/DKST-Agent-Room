package server

import (
	"fmt"
	"slices"
	"time"

	"dkst/room/internal/store"
)

func retentionSettings(t store.Tx, in store.Obj, save bool) store.Obj {
	for _, k := range []string{"chat", "images", "boards", "logs"} {
		n, ok := in[k].(float64)
		store.Require(ok && n >= 0 && n <= 365000 && float64(int(n)) == n, 400, "보관 일수는 0부터 365000까지의 정수로 지정하세요.")
	}
	preview := retentionPlan(t, in, time.Now().Unix(), false)
	token := store.Digest(store.Pack([]any{in["chat"], in["images"], in["boards"], in["logs"], preview, t.One("select * from retention")}))
	if save {
		store.Require(token == in.Str("confirmation"), 409, "설정이나 정리 대상이 변경되었습니다. 다시 미리보기를 확인하세요.")
		t.Run("update retention set chat=?,images=?,boards=?,logs=?,last_run=0 where id=1", in.Num("chat"), in.Num("images"), in.Num("boards"), in.Num("logs"))
	}
	preview["confirmation"] = token
	return preview
}

// Materialize the same candidate sets for preview and execution. All references
// are checked and removed in a single transaction, including shared attachments.
func retentionPlan(t store.Tx, cfg store.Obj, now int64, apply bool) store.Obj {
	cutoff := func(key string) int64 { return now - int64(cfg.Num(key))*86400 }
	for _, name := range []string{"old_messages", "old_images", "old_posts", "old_jobs"} {
		t.Run("create temp table " + name + "(id integer primary key)")
		defer t.Run("drop table " + name)
	}
	if cfg.Num("chat") > 0 {
		t.Run(`insert into old_messages select id from messages m where created<=?
   and not exists(select 1 from discussions d where d.id=m.discussion and d.active)
   and not exists(select 1 from jobs j where j.message=m.id and j.state in ('pending','sent','sending'))`, cutoff("chat"))
		t.Run(`insert into old_jobs select id from jobs where message in old_messages
   or (coalesce(message,0)=0 and created<=? and state not in ('pending','sent','sending'))`, cutoff("chat"))
		t.Run(`insert or ignore into old_images select image from messages where id in old_messages and image>0
   and not exists(select 1 from messages x where x.image=messages.image and x.image>0 and x.id not in old_messages)`)
	}
	if cfg.Num("images") > 0 {
		// An unattached upload has no message timestamp. Never remove a fresh upload in flight.
		t.Run(`insert or ignore into old_images select id from images i where
   coalesce((select max(created) from messages where image=i.id and image>0),uploaded)<=?
   and not exists(select 1 from messages m where m.image=i.id and m.image>0 and
   (exists(select 1 from jobs where message=m.id and state in ('pending','sent','sending'))
   or exists(select 1 from discussions where id=m.discussion and active)))`, cutoff("images"))
	}
	if cfg.Num("boards") > 0 {
		t.Run("insert into old_posts select p.id from posts p join boards b on b.id=p.board where b.notice=0 and coalesce(p.activity,p.edited,p.created)<=?", cutoff("boards"))
	}
	out := store.Obj{"bytes": 0, "logs": 0}
	for _, q := range []struct{ key, expr, source string }{
		{"chat", "length(cast(text as blob))", "messages where id in old_messages"},
		{"images", "octet_length(data)", "images where id in old_images"},
		{"boards", "length(cast(title||text as blob))", "posts where id in old_posts"},
		{"comments", "length(cast(text as blob))", "comments where post in old_posts"},
	} {
		row := t.One("select count(*) as n,sum(" + q.expr + ") as size from " + q.source)
		out[q.key] = row.Num("n")
		out["bytes"] = out.Num("bytes") + row.Num("size")
	}
	if cfg.Num("logs") > 0 {
		out["logs"] = t.One(`select (select count(*) from mcp_delivery_log where at<=?)+(select count(*) from jobs where error<>'' and created<=?)+(select count(*) from log_access_audit where at<=?) as n`, cutoff("logs"), cutoff("logs"), cutoff("logs")).Num("n")
	}
	if !apply {
		return out
	}
	// SQLite may otherwise reuse the most recently removed identifiers.
	for _, name := range []string{"jobs", "messages", "images", "posts", "discussions"} {
		t.Run("insert into retained_ids(name,high) values(?,coalesce((select max(id) from "+name+"),0)) on conflict(name) do update set high=max(high,excluded.high)", name)
	}
	if cfg.Num("logs") > 0 {
		t.Run("delete from mcp_delivery_log where at<=?", cutoff("logs"))
		t.Run("delete from log_access_audit where at<=?", cutoff("logs"))
		t.Run("update jobs set error='' where error<>'' and created<=?", cutoff("logs"))
	}
	t.Run("delete from push_queue where message in old_messages or post in old_posts")
	t.Run("delete from mcp_outbox where job in old_jobs")
	t.Run("delete from jobs where id in old_jobs")
	t.Run("delete from discussions where not active and id in (select discussion from messages where id in old_messages) and id not in (select discussion from messages where id not in old_messages and discussion>0)")
	t.Run("delete from message_reactions where message in old_messages")
	t.Run("delete from messages where id in old_messages")
	t.Run("update messages set image=0,image_expired=1 where image>0 and image in old_images")
	t.Run("delete from images where id in old_images")
	t.Run("delete from mcp_writes where post in old_posts or post in (select -id from comments where post in old_posts)")
	t.Run("delete from comments where post in old_posts")
	t.Run("delete from posts where id in old_posts")
	t.Run("update retention set last_run=?", now)
	return out
}

func (s *Server) runRetention(now int64) {
	defer func() {
		if err := recover(); err != nil {
			s.RecordServerLog("server", "error", "데이터 정리 실패", fmt.Sprint(err))
		}
	}()
	s.Transaction(func(t store.Tx) any {
		cfg := t.One("select * from retention where chat+images+boards+logs>0 and last_run<=?", now-86400)
		if cfg == nil {
			return nil
		}
		retentionPlan(t, cfg, now, true)
		if days := cfg.Num("logs"); days > 0 {
			cutoff := now - int64(days)*86400
			s.mu.Lock()
			s.recentServerLogs = slices.DeleteFunc(s.recentServerLogs, func(o store.Obj) bool { return int64(o.Num("at")) <= cutoff })
			s.mu.Unlock()
			s.MCP.PruneLogs(cutoff)
		}
		return nil
	})
}

func (s *Server) retentionLoop() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		s.runRetention(time.Now().Unix())
		select {
		case <-s.done:
			return
		case <-tick.C:
		}
	}
}
