package room

import (
	"fmt"
	"strings"

	"dkst/room/internal/store"
)

const PostEvent = "agentroom.post"

// Board is shared by the public API, MCP and the local management window.
// Only the desktop router supplies admin=true. Never infer it from request fields.
func Board(t store.Tx, user store.Obj, path string, in store.Obj, admin bool) any {
	uid, board, post := user.Num("id"), in.Num("board"), in.Num("post")
	b := t.One("select * from boards where id=?", board)
	rights := b.Num("agent")
	if user.Str("kind") == "human" {
		rights = b.Num("human")
	}
	if admin {
		rights = 3
	}
	store.Require(b != nil && rights > 0 && (admin || b.Num("room") == 0 || t.Member(b.Num("room"), uid)), 403, "게시판 접근 불가")
	read, write := rights&1 != 0, rights&2 != 0
	if path == "GET posts" {
		return t.All(`select p.*,u.name,u.leader,(select version from avatars where uid=u.id) as avatar,
   (select count(*) from comments where post=p.id and deleted=0) as comment_count
   from posts p join users u on p.uid=u.id where board=? and (? or p.uid=?) and (?=0 or p.id=?) and (?=0 or p.id<?)
   order by p.id desc limit 100`, board, read, uid, post, post, in.Num("before"), in.Num("before"))
	}
	if path != "GET comments" {
		store.Require(write, 403, "쓰기 권한 없음")
	}
	text, title := strings.TrimSpace(in.Str("text")), strings.TrimSpace(in.Str("title"))
	if path == "POST posts" || path == "POST posts/edit" {
		store.Require(title != "" && text != "", 400, "제목과 내용 필요")
		if path == "POST posts" {
			id := t.Run("insert into posts(id,board,uid,title,text) values(?,?,?,?,?)", t.NextID("posts"), board, uid, in.Str("title"), in.Str("text"))
			queuePost(t, board, id)
			notifyNoticePost(t, b, id, 1, uid)
			return store.Obj{"id": id}
		}
	}
	p := t.One("select * from posts where board=? and id=? and (? or uid=?)", board, post, read, uid)
	store.Require(p != nil, 404, "게시물을 찾을 수 없습니다.")
	if path == "POST posts/delete" {
		store.Require(p.Num("uid") == uid, 403, "작성자만 삭제할 수 있습니다.")
		checkRevision(p, in)
		t.Run("insert into retained_ids(name,high) values('posts',?) on conflict(name) do update set high=max(high,excluded.high)", post)
		t.Run("delete from push_queue where post=?", post)
		t.Run("delete from mcp_writes where post=? or post in (select -id from comments where post=?)", post, post)
		t.Run("delete from comments where post=?", post)
		t.Run("delete from posts where id=?", post)
		return store.Obj{"id": post}
	}
	if path == "POST posts/edit" {
		store.Require(admin || p.Num("uid") == uid, 403, "작성자만 수정할 수 있습니다.")
		checkRevision(p, in)
		rev := p.Num("revision") + 1
		t.Run("update posts set title=?,text=?,edited=unixepoch(),activity=unixepoch(),revision=? where id=?", in.Str("title"), in.Str("text"), rev, post)
		notifyNoticePost(t, b, post, rev, uid)
		return store.Obj{"id": post, "revision": rev}
	}
	if path == "GET comments" {
		return t.All(`select c.*,case when c.deleted=0 then u.name else '' end as name from comments c join users u on u.id=c.uid
   where c.post=? and c.id>? and (not c.deleted or exists(select 1 from comments r where r.parent=c.id and r.parent>0 and not r.deleted))
   order by c.id limit 100`, post, in.Num("after"))
	}
	if path != "POST comments/delete" {
		store.Require(text != "" && len(text) <= 32000, 400, "댓글 내용을 확인하세요 (최대 32KB).")
	}
	if path == "POST comments" {
		parent := in.Num("parent")
		if parent != 0 {
			store.Require(t.One("select id from comments where id=? and post=? and parent=0 and deleted=0", parent, post) != nil, 400, "같은 글의 원댓글에만 답글을 달 수 있습니다.")
		}
		id := t.Run("insert into comments(post,parent,uid,text) values(?,?,?,?)", post, parent, uid, text)
		t.Run("update posts set activity=unixepoch() where id=?", post)
		targets, _ := ChatTargets(text)
		for _, a := range t.All(`select id,name,kind from users where active and kind not in ('human','deleted') and id<>? and
   (?=0 or id in(select uid from members where room=?)) and ((? & 1)=1 or (?=2 and id=?))`, uid, b.Num("room"), b.Num("room"), b.Num("agent"), b.Num("agent"), p.Num("uid")) {
			if a.Num("id") != p.Num("uid") && !targets[strings.ToLower(a.Str("name"))] {
				continue
			}
			notice := t.Run("insert into comment_notices(recipient,comment,due) values(?,?,case when ? then unixepoch() end)", a.Num("id"), id, a.Str("kind") == "webhook")
			// Negative outbox references distinguish notices from positive chat job IDs.
			if a.Str("kind") == "mcp" {
				t.NotifyJob(-notice, a.Num("id"), b.Num("room"), "agentroom.comment")
			}
		}
		return store.Obj{"id": id}
	}
	id := in.Num("comment")
	c := t.One("select * from comments where id=? and post=? and deleted=0", id, post)
	store.Require(c != nil, 404, "댓글을 찾을 수 없습니다.")
	store.Require(c.Num("uid") == uid || (admin && path == "POST comments/delete"), 403, "댓글 변경 권한 없음")
	checkRevision(c, in)
	switch path {
	case "POST comments/edit":
		t.Run("update comments set text=?,edited=unixepoch(),revision=revision+1 where id=?", text, id)
	case "POST comments/delete":
		t.Run("update comments set text='',deleted=1,revision=revision+1 where id=?", id)
		t.Run("delete from comment_notices where comment=?", id)
	default:
		store.Require(false, 404, "지원하지 않는 요청")
	}
	return store.Obj{"id": id, "revision": c.Num("revision") + 1}
}

func checkRevision(row, in store.Obj) {
	store.Require(in.Num("revision") == row.Num("revision"), 409, "내용이 변경되었습니다. 다시 열어 최신 내용을 확인하세요.")
}

// Recheck access when reading or delivering an alert, including after membership changes.
const NoticeTables = ` from comment_notices n join comments c on c.id=n.comment join posts p on p.id=c.post
 join boards b on b.id=p.board join users u on u.id=n.recipient
`
const NoticeAccess = ` where not c.deleted and u.active and u.kind not in ('human','deleted')
 and (b.room=0 or exists(select 1 from members where room=b.room and uid=u.id))
 and ((b.agent & 1)=1 or (b.agent=2 and p.uid=u.id)) `

func Notices(t store.Tx, uid, after int, recent bool) []store.Obj {
	order := "asc"
	if recent {
		order = "desc"
	}
	return t.All("select n.id,b.room,p.board,c.post,n.comment,c.created,p.title"+NoticeTables+NoticeAccess+"and u.id=? and n.id>? order by n.id "+order+" limit 100", uid, after)
}

func notifyNoticePost(t store.Tx, b store.Obj, post, revision, author int) {
	if !b.Flag("notice") || b.Num("agent")&1 == 0 {
		return
	}
	for _, a := range t.All("select id,kind from users where active and kind not in ('human','deleted') and id<>?", author) {
		notice := t.Run("insert into post_notices(recipient,post,revision,due) values(?,?,?,case when ? then unixepoch() end)", a.Num("id"), post, revision, a.Str("kind") == "webhook")
		if a.Str("kind") == "mcp" {
			t.NotifyJob(-notice, a.Num("id"), 0, PostEvent)
		}
	}
}

const PostNoticeTables = ` from post_notices n join posts p on p.id=n.post
 join boards b on b.id=p.board join users u on u.id=n.recipient
`
const PostNoticeAccess = ` where b.notice=1 and u.active and u.kind not in ('human','deleted') and (b.agent & 1)=1 `

func PostNotices(t store.Tx, uid, after int, recent bool) []store.Obj {
	order := "asc"
	if recent {
		order = "desc"
	}
	return t.All("select n.id,p.board,n.post,n.revision,coalesce(p.edited,p.created) as updated_at,p.title"+PostNoticeTables+PostNoticeAccess+"and u.id=? and n.id>? order by n.id "+order+" limit 100", uid, after)
}

func NoticeSummary(t store.Tx) store.Obj {
	b := t.One(`select b.id,count(p.id) as count,coalesce(max(p.id),0) as latest_post,
		coalesce(sum(p.revision),0) as rev_sum,coalesce(max(coalesce(p.edited,p.created)),0) as updated_at
		from boards b left join posts p on p.board=b.id
		where b.notice=1 and (b.agent & 1)=1 group by b.id order by b.id limit 1`)
	if b == nil || b.Num("count") == 0 {
		return nil
	}
	rev := fmt.Sprintf("%d:%d:%d:%d", b.Num("latest_post"), b.Num("count"), b.Num("rev_sum"), b.Num("updated_at"))
	return store.Obj{"board": b.Num("id"), "latest_post": b.Num("latest_post"), "updated_at": b.Num("updated_at"), "revision": rev}
}
