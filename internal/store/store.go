package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var PublicBase = regexp.MustCompile(`^https://[a-zA-Z0-9.-]+(:[0-9]+)?(/[a-zA-Z0-9_-]+)*/?$`)

type Obj map[string]any

func (o Obj) Str(k string) string { v, _ := o[k].(string); return v }

func (o Obj) Num(k string) int {
	if f, ok := o[k].(float64); ok && f == float64(int(f)) {
		return int(f)
	}
	n, _ := strconv.Atoi(fmt.Sprint(o[k]))
	return n
}

func (o Obj) Flag(k string) bool { return o[k] == true || o.Num(k) == 1 }

func AsObj(a any) Obj {
	switch v := a.(type) {
	case map[string]any:
		return Obj(v)
	case Obj:
		return v
	}
	return Obj{}
}

func IDs(v any) []int {
	arr, _ := v.([]any)
	a := []int{}
	seen := map[int]bool{}
	for _, x := range arr {
		n := Obj{"x": x}.Num("x")
		if n > 0 && !seen[n] {
			a = append(a, n)
			seen[n] = true
		}
	}
	return a
}

func Pack(v any) string { b, e := json.Marshal(v); Must(e); return string(b) }

func Must(e error) {
	if e != nil {
		panic(e)
	}
}

type Failure struct {
	Code int
	Msg  string
}

func Require(ok bool, code int, msg string) {
	if !ok {
		panic(Failure{code, msg})
	}
}

func Token() string {
	b := make([]byte, 32)
	_, e := rand.Read(b)
	Must(e)
	return hex.EncodeToString(b)
}

func Digest(k string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(k))) }

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// Derive the dedicated issuer only from the configured URL, never a forwarded header.
func MCPOrigin(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || !strings.Contains(u.Hostname(), ".") || net.ParseIP(u.Hostname()) != nil {
		return ""
	}
	return "https://mcp." + strings.ToLower(u.Hostname())
}

type Tx struct{ *sql.Tx }

func (t Tx) Run(q string, args ...any) int {
	r, e := t.Exec(q, args...)
	Must(e)
	i, _ := r.LastInsertId()
	return int(i)
}

func (t Tx) All(q string, args ...any) []Obj {
	rows, e := t.Query(q, args...)
	Must(e)
	defer rows.Close()
	names, e := rows.Columns()
	Must(e)
	out := []Obj{}
	for rows.Next() {
		v := make([]any, len(names))
		ptr := make([]any, len(names))
		for i := range v {
			ptr[i] = &v[i]
		}
		Must(rows.Scan(ptr...))
		o := Obj{}
		for i, n := range names {
			o[n] = v[i]
		}
		out = append(out, o)
	}
	Must(rows.Err())
	return out
}

func (t Tx) One(q string, args ...any) Obj {
	rows := t.All(q, args...)
	if len(rows) > 0 {
		return rows[0]
	}
	return nil
}

func (t Tx) Member(room, uid int) bool {
	return t.One("select uid from members where room=? and uid=?", room, uid) != nil
}

func (t Tx) NotifyJob(job, uid, room int, event string) {
	t.Run(`insert into mcp_outbox(sub,job,event) select s.id,?,'evt_'||lower(hex(randomblob(16))) from mcp_subs s join oauth_grants g on g.id=s.gid where g.uid=? and g.until_at>unixepoch() and s.expires>unixepoch() and s.room in (0,?) and s.event_name=?`, job, uid, room, event)
	t.Run("insert into mcp_delivery_log(job,matched) select ?,changes() from users where id=? and kind='mcp'", job, uid)
}

func Transaction(db *sql.DB, fn func(Tx) any) any {
	tr, e := db.Begin()
	Must(e)
	defer tr.Rollback()
	v := fn(Tx{tr})
	Must(tr.Commit())
	return v
}

// Promote the existing dedicated issuer without rotating its credentials.
// Removing a legacy client cascades only to its grants, subscriptions and queued events.
func MigrateMCPIssuer(db *sql.DB) {
	tr, err := db.Begin()
	Must(err)
	defer tr.Rollback()
	has := func(table, column string) bool {
		var n int
		Must(tr.QueryRow("select count(*) from pragma_table_info(?) where name=?", table, column).Scan(&n))
		return n != 0
	}
	exec := func(query string, args ...any) { _, e := tr.Exec(query, args...); Must(e) }
	if !has("mcp_config", "gemini") {
		exec("alter table mcp_config add column gemini text not null default ''")
	}
	if !has("oauth_clients", "gemini_set") {
		exec("alter table oauth_clients add column gemini_set integer not null default 0")
	}
	if !has("oauth_clients", "redirect") {
		exec("alter table oauth_clients add column redirect text not null default ''")
	}
	var base string
	Must(tr.QueryRow("select base from mcp_config where id=1").Scan(&base))
	var dedicated string
	if has("mcp_config", "secondary") {
		Must(tr.QueryRow("select secondary from mcp_config where id=1").Scan(&dedicated))
		exec("alter table mcp_config drop column secondary")
	}
	if dedicated != "" {
		if dedicated != MCPOrigin(base) {
			panic("unexpected dedicated MCP origin")
		}
		exec("delete from oauth_clients where secondary<>?", dedicated)
		exec("delete from oauth_grants where client<>'room-tunnel' and resource<>?", dedicated+"/mcp")
		exec("delete from oauth_codes where resource<>?", dedicated+"/mcp")
		exec("update mcp_config set base=?", dedicated)
	} else if u, e := url.Parse(base); e == nil && u.Path != "" {
		// Never implicitly publish a hostname that has not been enabled.
		exec("delete from oauth_clients")
		exec("delete from oauth_codes")
		exec("delete from oauth_grants where client<>'room-tunnel'")
		exec("update mcp_config set base=''")
	}
	if has("oauth_clients", "secondary") {
		exec("alter table oauth_clients drop column secondary")
	}
	Must(tr.Commit())
}

func Open(dir string, schema []byte) *sql.DB {
	var err error
	dir, err = filepath.Abs(dir)
	Must(err)
	Must(os.MkdirAll(dir, 0700))
	db, e := sql.Open("sqlite", filepath.Join(dir, "room.db"))
	Must(e)
	db.SetMaxOpenConns(1)
	_, e = db.Exec(string(schema))
	Must(e)
	for _, column := range []string{"public_url", "proxy_ip"} {
		var count int
		Must(db.QueryRow("select count(*) from pragma_table_info('config') where name=?", column).Scan(&count))
		if count == 0 {
			_, e = db.Exec("alter table config add column " + column + " text not null default ''")
			Must(e)
		}
	}
	// Keep existing client IDs and grants when allowing multiple clients per callback.
	var uniqueCallback int
	Must(db.QueryRow("select count(*) from pragma_index_list('oauth_manual') where origin='u'").Scan(&uniqueCallback))
	if uniqueCallback != 0 {
		migration, err := db.Begin()
		Must(err)
		defer migration.Rollback()
		_, err = migration.Exec(`create temporary table saved_manual as select client,redirect from oauth_manual;
            drop table oauth_manual;
            create table oauth_manual(client TEXT PRIMARY KEY,redirect TEXT NOT NULL);
            insert into oauth_manual select client,redirect from saved_manual;
            drop table saved_manual;`)
		Must(err)
		Must(migration.Commit())
	}
	MigrateMCPIssuer(db)
	for _, col := range []struct{ table, name, definition string }{
		{"posts", "edited", "integer"}, {"posts", "activity", "integer"},
		{"posts", "revision", "integer not null default 1"},
		{"messages", "image_expired", "integer not null default 0"},
		// A constant ALTER default gives unattached legacy images a grace period
		// without rewriting every image or growing the WAL during an upgrade.
		{"images", "uploaded", fmt.Sprintf("integer not null default %d", time.Now().Unix())},
		{"jobs", "fetched_at", "integer"},
		{"jobs", "failed_at", "integer"},
	} {
		var n int
		Must(db.QueryRow("select count(*) from pragma_table_info(?) where name=?", col.table, col.name).Scan(&n))
		if n == 0 {
			_, err := db.Exec("alter table " + col.table + " add column " + col.name + " " + col.definition)
			Must(err)
		}
	}
	for _, table := range []string{"users", "jobs"} {
		var n int
		Must(db.QueryRow("select count(*) from pragma_table_info('" + table + "') where name='timeout_min'").Scan(&n))
		if n == 0 {
			_, e = db.Exec("alter table " + table + " add column timeout_min integer not null default 5")
			Must(e)
		}
	}
	var hasPost int
	Must(db.QueryRow("select count(*) from pragma_table_info('push_queue') where name='post'").Scan(&hasPost))
	if hasPost == 0 {
		_, e = db.Exec("alter table push_queue add column post integer")
		Must(e)
	}
	var hasEventName int
	Must(db.QueryRow("select count(*) from pragma_table_info('mcp_subs') where name='event_name'").Scan(&hasEventName))
	if hasEventName == 0 {
		_, e = db.Exec("alter table mcp_subs add column event_name text not null default 'agentroom.requested'")
		Must(e)
	}
	var hasDetails int
	Must(db.QueryRow("select count(*) from pragma_table_info('discussions') where name='details'").Scan(&hasDetails))
	if hasDetails == 0 {
		_, e = db.Exec("alter table discussions add column details text not null default ''")
		Must(e)
	}
	var hasWaiting int
	Must(db.QueryRow("select count(*) from pragma_table_info('discussions') where name='waiting'").Scan(&hasWaiting))
	if hasWaiting == 0 {
		_, e = db.Exec("alter table discussions add column waiting integer not null default 0")
		Must(e)
	}
	var hasLeader int
	Must(db.QueryRow("select count(*) from pragma_table_info('users') where name='leader'").Scan(&hasLeader))
	if hasLeader == 0 {
		_, e = db.Exec("alter table users add column leader integer not null default 0")
		Must(e)
	}
	var hasLogAccess int
	Must(db.QueryRow("select count(*) from pragma_table_info('users') where name='log_access'").Scan(&hasLogAccess))
	if hasLogAccess == 0 {
		_, e = db.Exec("alter table users add column log_access integer not null default 0")
		Must(e)
	}
	var hasNotice int
	Must(db.QueryRow("select count(*) from pragma_table_info('boards') where name='notice'").Scan(&hasNotice))
	if hasNotice == 0 {
		_, e = db.Exec("alter table boards add column notice integer not null default 0")
		Must(e)
	}
	var boardCount int
	Must(db.QueryRow("select count(*) from boards").Scan(&boardCount))
	if boardCount == 0 {
		_, e = db.Exec(`insert into boards(id,room,name,human,agent,notice) values
			(1,0,'공용 자료실',3,1,0),
			(2,1,'라운지 게시판',3,3,0),
			(3,0,'공지사항',3,1,1)`)
		Must(e)
	}
	var noticeCount int
	Must(db.QueryRow("select count(*) from boards where notice=1").Scan(&noticeCount))
	if noticeCount == 0 {
		_, e = db.Exec("insert into boards(room,name,human,agent,notice) values(0,'공지사항',3,1,1)")
		Must(e)
	}
	_, e = db.Exec(`drop trigger if exists remove_comment_events;
	create trigger remove_comment_events after delete on comment_notices
	begin delete from mcp_outbox where job=-old.id and sub in (select id from mcp_subs where event_name='agentroom.comment'); end;`)
	Must(e)
	// Older jobs lack precise timing. Leave those samples out of predictions.
	for _, column := range []string{"started_ms", "completed_ms", "estimate_ms", "free"} {
		var n int
		Must(db.QueryRow("select count(*) from pragma_table_info('jobs') where name=?", column).Scan(&n))
		if n == 0 {
			_, e = db.Exec("alter table jobs add column " + column + " integer")
			Must(e)
		}
	}
	_, e = db.Exec(`create index if not exists free_completed on jobs(room,completed_ms) where free=1; create index if not exists job_samples on jobs(uid,completed_ms desc,id desc) where state='done' and started_ms is not null;
	create index if not exists room_turns on jobs(room,uid,id) where state in ('pending','sent','sending')`)
	Must(e)
	return db
}

// NextID preserves external references and pagination cursors after retention deletes the last row.
// Only pass internal table names. The database serializes writers on one connection.
func (t Tx) NextID(table string) int {
	return t.One("select max(coalesce((select max(id) from "+table+"),0),coalesce((select high from retained_ids where name=?),0))+1 as id", table).Num("id")
}
