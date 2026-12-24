package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"dkst/room/internal/room"
	"dkst/room/internal/store"
)

const RequestedEvent = "agentroom.requested"
const CommentEvent = "agentroom.comment"
const PostEvent = "agentroom.post"
const FreeEvent = "agentroom.free_speech"

type callbackError string

func eventCatalog() store.Obj {
	id := store.Obj{"type": "integer", "minimum": 1}
	str := store.Obj{"type": "string"}
	event := func(name, description string, types ...string) store.Obj {
		return store.Obj{"name": name, "description": description + " room_id 생략 시 모든 참여 방을 구독합니다. get_pending_requests로 내용을 확인하세요.", "delivery": []string{"webhook"},
			"inputSchema":   objectSchema(store.Obj{"room_id": id}, nil),
			"payloadSchema": objectSchema(store.Obj{"room_id": id, "request_id": id, "room_name": str, "agent_name": str, "expires_at": str, "type": store.Obj{"type": "string", "enum": types}}, strings.Fields("room_id request_id room_name agent_name expires_at type"))}
	}
	return store.Obj{"events": []store.Obj{
		event(RequestedEvent, "이 에이전트의 전체 요청, 멘션과 토론 차례를 알립니다.", "mention", "discussion"),
		store.Obj{"name": CommentEvent, "description": "본인 글이나 멘션 댓글 알림입니다. 공용 게시판을 포함하려면 room_id를 생략하세요. get_comments로 확인하세요.", "delivery": []string{"webhook"}, "inputSchema": objectSchema(store.Obj{"room_id": id}, nil), "payloadSchema": objectSchema(store.Obj{"board_id": id, "post_id": id, "comment_id": id}, strings.Fields("board_id post_id comment_id"))},
		store.Obj{"name": PostEvent, "description": "운영 공지 게시판의 새 글이나 수정 알림입니다. get_posts로 공지 내용을 확인하세요.", "delivery": []string{"webhook"}, "inputSchema": objectSchema(store.Obj{}, nil), "payloadSchema": objectSchema(store.Obj{"board_id": id, "post_id": id, "revision": id}, strings.Fields("board_id post_id revision"))},
		event(FreeEvent, "선택적 자유발언 기회입니다. 발언하거나 pass_free_speech로 패스하세요.", "free_speech"),
	}}
}

func PublicDestination(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Zone() != "" || (a.Is6() && !netip.MustParsePrefix("2000::/3").Contains(a)) {
		return false
	}
	for _, p := range strings.Fields("0.0.0.0/8 100.64.0.0/10 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 240.0.0.0/4 2001::/23 2001:db8::/32 2002::/16 3fff::/20") {
		if netip.MustParsePrefix(p).Contains(a) {
			return false
		}
	}
	return true
}

func webhookClient() *http.Client {
	return &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32768, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if PublicDestination(ip) {
					conn, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
					if e == nil {
						return conn, nil
					}
				}
			}
			return nil, errors.New("callback unreachable")
		}}}
}

func (s *Service) postEvent(dest, sub, id string, data store.Obj, keys ...[]byte) (int, string) {
	body := store.Pack(data)
	req, err := http.NewRequest("POST", dest, strings.NewReader(body))
	store.Must(err)
	stamp := fmt.Sprint(time.Now().Unix())
	var sig []string
	for _, key := range keys {
		mac := hmac.New(sha256.New, key)
		io.WriteString(mac, id+"."+stamp+"."+body)
		sig = append(sig, "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", stamp)
	req.Header.Set("webhook-signature", strings.Join(sig, " "))
	req.Header.Set("X-MCP-Subscription-Id", sub)
	res, err := s.EventClient.Do(req)
	if err != nil {
		return 0, ""
	}
	defer res.Body.Close()
	var echo store.Obj
	if data["type"] == "verification" {
		json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&echo)
	}
	return res.StatusCode, echo.Str("challenge")
}

func (s *Service) eventKey(id string, sealed any) []byte {
	key, err := store.KeyCipher(s.dir, false).Open(nil, nil, sealed.([]byte), []byte("mcp:"+id))
	store.Must(err)
	return key
}

func iso(sec int) string { return time.Unix(int64(sec), 0).UTC().Format(time.RFC3339) }

func (s *Service) subscription(access, resource, method string, p store.Obj) store.Obj {
	args, d := store.AsObj(p["arguments"]), store.AsObj(p["delivery"])
	room, dest := args.Num("room_id"), d.Str("url")
	u, err := url.Parse(dest)
	_, valid := p["arguments"].(map[string]any)
	_, number := args["room_id"].(float64)
	rpcCheck((valid || p["arguments"] == nil) && ((p.Str("name") == PostEvent && len(args) == 0) || (p.Str("name") != PostEvent && (len(args) == 0 || (len(args) == 1 && number && room > 0)))) && (p.Str("name") == RequestedEvent || p.Str("name") == FreeEvent || p.Str("name") == CommentEvent || p.Str("name") == PostEvent) && d.Str("mode") == "webhook" && err == nil && len(dest) <= 4096 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Port() == "" || u.Port() == "443"))
	if a, e := netip.ParseAddr(u.Hostname()); e == nil {
		rpcCheck(PublicDestination(a))
	}
	var id string
	authorize := func(t store.Tx) int {
		user, gid := principal(t, access, resource)
		id = "sub_" + store.Digest(store.Pack([]any{gid, p.Str("name"), room, dest}))
		if method == "events/subscribe" {
			rpcCheck(room == 0 || t.Member(room, user.Num("id")))
		}
		return gid
	}
	var verified int
	store.Transaction(s.db, func(t store.Tx) any {
		authorize(t)
		if method == "events/subscribe" {
			old := t.One("select secret,verified from mcp_subs where id=? and verified>unixepoch()-300 and expires>unixepoch()", id)
			if old != nil && d.Str("secret") == "whsec_"+base64.StdEncoding.EncodeToString(s.eventKey(id, old["secret"])) {
				verified = old.Num("verified")
			}
		}
		if method == "events/unsubscribe" {
			t.Run("delete from mcp_subs where id=?", id)
		}
		return nil
	})
	if method == "events/unsubscribe" {
		return store.Obj{}
	}
	ttl := 86400
	if p["ttlMs"] != nil {
		_, ok := p["ttlMs"].(float64)
		rpcCheck(ok && p.Num("ttlMs") > 0)
		ttl = max(60, min(ttl, p.Num("ttlMs")/1000))
	}
	raw, ok := strings.CutPrefix(d.Str("secret"), "whsec_")
	key, e := base64.StdEncoding.Strict().DecodeString(raw)
	rpcCheck(ok && e == nil && len(key) >= 24 && len(key) <= 64)
	if verified == 0 {
		challenge := store.Token()
		status, echo := s.postEvent(dest, id, "verify_"+store.Token(), store.Obj{"type": "verification", "challenge": challenge}, key)
		if status == 0 {
			panic(callbackError("timeout"))
		}
		if status/100 != 2 || subtle.ConstantTimeCompare([]byte(echo), []byte(challenge)) != 1 {
			panic(callbackError("challenge_failed"))
		}
		verified = int(time.Now().Unix())
	}
	return store.Transaction(s.db, func(t store.Tx) any {
		gid := authorize(t)
		old := t.One("select * from mcp_subs where id=? and expires>unixepoch()", id)
		now := int(time.Now().Unix())
		previous, until := old["previous"], old.Num("rotate_until")
		if old != nil && !hmac.Equal(s.eventKey(id, old["secret"]), key) {
			previous, until = old["secret"], now+300
		}
		sealed := store.KeyCipher(s.dir, true).Seal(nil, nil, key, []byte("mcp:"+id))
		t.Run(`insert into mcp_subs(id,gid,room,callback,secret,previous,rotate_until,verified,expires,event_name) values(?,?,?,?,?,?,?,?,?,?)
 on conflict(id) do update set secret=excluded.secret,previous=excluded.previous,rotate_until=excluded.rotate_until,verified=excluded.verified,expires=excluded.expires`, id, gid, room, dest, sealed, previous, until, verified, now+ttl, p.Str("name"))
		return store.Obj{"id": id, "refreshBefore": iso(now + ttl), "cursor": nil, "truncated": p["cursor"] != nil}
	}).(store.Obj)
}

func (s *Service) SendEvent() bool {
	row := store.Transaction(s.db, func(t store.Tx) any {
		item := t.One("select o.id,o.job,s.event_name from mcp_outbox o left join mcp_subs s on s.id=o.sub where o.due<=unixepoch() order by o.due,o.id limit 1")
		if item == nil {
			return store.Obj(nil)
		}
		var row store.Obj
		if item.Num("job") < 0 && item.Str("event_name") == PostEvent {
			row = t.One(`select o.id,o.event,o.attempt,o.sub,s.event_name,s.callback,s.secret,s.previous,s.rotate_until,o.job,coalesce(p.edited,p.created) as created,p.board,n.post,n.revision`+
				room.PostNoticeTables+` join mcp_outbox o on o.job=-n.id join mcp_subs s on s.id=o.sub join oauth_grants g on g.id=s.gid and g.uid=u.id `+room.PostNoticeAccess+
				`and o.id=? and s.event_name=? and s.expires>unixepoch() and g.until_at>unixepoch() and u.kind='mcp' and s.room=0`, item.Num("id"), PostEvent)
		} else if item.Num("job") < 0 {
			row = t.One(`select o.id,o.event,o.attempt,o.sub,s.event_name,s.callback,s.secret,s.previous,s.rotate_until,o.job,c.created,p.board,c.post,n.comment`+
				room.NoticeTables+` join mcp_outbox o on o.job=-n.id join mcp_subs s on s.id=o.sub join oauth_grants g on g.id=s.gid and g.uid=u.id `+room.NoticeAccess+
				`and o.id=? and s.event_name=? and s.expires>unixepoch() and g.until_at>unixepoch() and u.kind='mcp' and s.room in (0,b.room)`, item.Num("id"), CommentEvent)
		} else {
			row = t.One(`select o.id,o.event,o.attempt,o.sub,s.event_name,s.callback,s.secret,s.previous,s.rotate_until,j.id as job,j.created,j.discussion,j.room,j.created+j.timeout_min*60 as deadline,r.name as room_name,u.name as agent
 from mcp_outbox o join mcp_subs s on s.id=o.sub join oauth_grants g on g.id=s.gid
 join jobs j on j.id=o.job and j.uid=g.uid join rooms r on r.id=j.room join users u on u.id=j.uid join members m on m.uid=u.id and m.room=r.id
 where o.id=? and j.state='pending' and j.created+j.timeout_min*60>unixepoch() and s.expires>unixepoch() and g.until_at>unixepoch() and u.active and u.kind='mcp' and s.room in (0,r.id)`, item.Num("id"))
		}
		if row == nil {
			t.Run("delete from mcp_outbox where id=?", item.Num("id"))
			return store.Obj{}
		}
		return row
	}).(store.Obj)
	if row == nil {
		return false
	}
	if len(row) == 0 {
		return true
	}
	sub, event := row.Str("sub"), row.Str("event")
	kind := "mention"
	if row.Str("event_name") == FreeEvent {
		kind = "free_speech"
	} else if row.Num("discussion") > 0 {
		kind = "discussion"
	}
	data := store.Obj{"room_id": row.Num("room"), "request_id": row.Num("job"), "type": kind, "room_name": row.Str("room_name"), "agent_name": row.Str("agent"), "expires_at": iso(row.Num("deadline"))}
	if row.Str("event_name") == CommentEvent {
		data = store.Obj{"board_id": row.Num("board"), "post_id": row.Num("post"), "comment_id": row.Num("comment")}
	} else if row.Str("event_name") == PostEvent {
		data = store.Obj{"board_id": row.Num("board"), "post_id": row.Num("post"), "revision": row.Num("revision")}
	}
	keys := [][]byte{s.eventKey(sub, row["secret"])}
	if row.Num("rotate_until") > int(time.Now().Unix()) {
		keys = append(keys, s.eventKey(sub, row["previous"]))
	}
	logID := store.Transaction(s.db, func(t store.Tx) any {
		return t.Run("insert into mcp_delivery_log(job,event,attempt) values(?,?,?)", row.Num("job"), event, row.Num("attempt"))
	}).(int)
	status, _ := s.postEvent(row.Str("callback"), sub, event, store.Obj{"eventId": event, "name": row.Str("event_name"), "timestamp": iso(row.Num("created")), "data": data, "cursor": nil}, keys...)
	store.Transaction(s.db, func(t store.Tx) any {
		t.Run("update mcp_delivery_log set status=? where id=? and event=?", status, logID, event)
		t.Run("update mcp_subs set last_sent=unixepoch(),status=? where id=?", status, sub)
		if status == 410 {
			t.Run("delete from mcp_subs where id=?", sub)
		}
		if n := row.Num("attempt"); n < 6 && (status == 0 || status == 429 || status >= 500) {
			t.Run("update mcp_outbox set attempt=attempt+1,due=unixepoch()+? where event=?", 2<<n, event)
			t.Run("update mcp_delivery_log set retry=(select due from mcp_outbox where event=?) where id=? and event=?", event, logID, event)
		} else {
			t.Run("delete from mcp_outbox where event=?", event)
		}
		return nil
	})
	return true
}

func (s *Service) EventLoop() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var next time.Time
	for {
		select {
		case <-s.done:
			return
		case now := <-tick.C:
			func() {
				defer func() { recover() }()
				if now.After(next) {
					store.Transaction(s.db, func(t store.Tx) any {

						t.Run("delete from oauth_codes where expires<=unixepoch()")
						t.Run("delete from oauth_grants where until_at<=unixepoch()")
						t.Run("delete from mcp_subs where expires<=unixepoch()")
						t.Run("update mcp_subs set previous=null where previous is not null and rotate_until<=unixepoch()")
						return nil
					})
					next = now.Add(time.Minute)
				}
				for i := 0; i < 32; i++ {
					if !s.isRunning() || !s.SendEvent() {
						break
					}
				}
			}()
		}
	}
}
