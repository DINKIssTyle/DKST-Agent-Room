package server

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dkst/room/internal/mcp"
	"dkst/room/internal/room"
	"dkst/room/internal/speech"
	"dkst/room/internal/store"
	"dkst/room/internal/webhooklog"
)

var alias = regexp.MustCompile("^[가-힣a-zA-Z0-9_.-]{1,32}$")

func (s *Server) manage(t store.Tx, p string, in store.Obj) any {
	id := in.Num("id")
	name := strings.TrimSpace(in.Str("name"))
	switch p {
	case "retention-preview", "retention-save":
		return retentionSettings(t, in, p == "retention-save")
	case "board-posts", "board-comments", "board-edit", "board-delete-comment":
		return room.Board(t, nil, map[string]string{"board-posts": "GET posts", "board-comments": "GET comments", "board-edit": "POST posts/edit", "board-delete-comment": "POST comments/delete"}[p], in, true)
	case "open-folder":
		dir := s.Dir
		if in.Str("folder") == "voices" {
			dir = s.Speech.VoiceFolder()
		} else {
			store.Require(in.Str("folder") == "data", 400, "폴더 종류 오류")
		}
		return func() any {
			path, err := filepath.Abs(dir)
			store.Must(err)
			store.Must(os.MkdirAll(path, 0700))
			store.Must(application.Get().Browser.OpenFile(path))
			return store.Obj{"ok": true}
		}
	case "voices":
		return s.Speech.VoiceList()
	case "voice-preview":
		return s.Speech.Preview(in.Str("reference"))
	case "voice-example":
		return s.Speech.Audio("tts", store.Obj{"text": speech.Example, "voice": in.Str("voice")})
	case "voice-discard":
		s.Speech.Discard(in.Str("draft"))
	case "voice-save":
		return s.Speech.SaveVoice(in.Str("draft"), name)
	case "voice-users":
		return s.voiceUsers(t, in.Str("voice"))
	case "voice-delete":
		voice := in.Str("voice")
		affected := s.voiceUsers(t, voice)
		store.Require(store.Pack(affected) == store.Pack(in["users"]), 409, "사용자가 변경되었습니다. 목록을 다시 확인하세요.")
		t.Run("update users set voice='' where voice=?", voice)
		s.Speech.DeleteVoice(voice)
	case "avatar-presets":
		return s.avatarPresets()
	case "tunnel-start":
		s.MCP.ConfigureTunnel(t, in)
		return func() any { s.MCP.ResumeTunnel(); return store.Obj{} }
	case "tunnel-stop", "tunnel-clear":
		t.Run("delete from oauth_grants where client='room-tunnel'")
		if p == "tunnel-clear" {
			t.Run("delete from room_tunnel")
		}
		return func() any { s.MCP.StopTunnel(); return store.Obj{} }
	case "tunnel-status":
		return s.MCP.TunnelStatus(t)
	case "iis-config":
		config := iisConfig(in)
		if in.Str("save") == "1" {
			return func() any { return saveIISConfig(config.Str("xml")) }
		}
		return config
	case "choose-file":
		title := map[string]string{"executable": "OpenAI tunnel-client 선택", "cert": "TLS 인증서 체인 선택", "keyfile": "TLS 개인 키 선택"}[in.Str("field")]
		store.Require(title != "", 400, "파일 종류 오류")
		// Wait for the OS dialog only after releasing the SQLite transaction.
		return func() any {
			picker := application.Get().Dialog.OpenFile().SetTitle(title)
			if path := in.Str("current"); filepath.IsAbs(path) {
				picker.SetDirectory(filepath.Dir(path))
			}
			path, err := picker.PromptForSingleSelection()
			if err != nil {
				panic(store.Failure{Code: 400, Msg: err.Error()})
			}
			return store.Obj{"path": path}
		}
	case "open":
		s.mu.Lock()
		target, running := s.status, s.httpd != nil
		s.mu.Unlock()
		store.Require(running, 400, "서버가 정지되었습니다")
		target = strings.ReplaceAll(strings.ReplaceAll(target, "[::]", "localhost"), "0.0.0.0", "localhost")
		if base := t.One("select public_url from config").Str("public_url"); base != "" {
			target = base + "/"
		}
		store.Must(application.Get().Browser.OpenURL(target))
	case "remove-push":
		store.Require(t.One("select id from push_info where id=?", id) != nil, 404, "이미 해제된 기기입니다.")
		t.Run("delete from push_devices where device=(select device from push_info where id=?)", id)
	case "mcp-client":
		return mcp.ManualClient(t, in)
	case "mcp-client-remove":
		t.Run("delete from oauth_clients where id=? and id in(select client from oauth_manual)", in.Str("client"))
	case "mcp-gemini":
		return mcp.ConfigureGemini(t, in)
	case "mcp-settings":
		return mcp.ConfigureMCP(t, in)
	case "mcp-disconnect":
		t.Run("delete from oauth_grants where id=?", id)
	case "mcp-unsubscribe":
		t.Run("delete from mcp_subs where id=?", in.Str("subscription"))
	case "mcp-delivery":
		store.Require(id > 0, 400, "요청 ID를 입력하세요")
		report, err := webhooklog.Report(t.Tx, id)
		store.Must(err)
		return store.Obj{"text": report}
	case "mcp-trace":
		return s.MCP.Trace()
	case "state":
		s.mu.Lock()
		status, running := s.status, s.httpd != nil
		serverLogs := append([]store.Obj{}, s.recentServerLogs...)
		s.mu.Unlock()
		recent, registrations := s.MCP.Recent()
		devices := t.All(`select i.id,i.label,i.registered,i.last_attempt,i.status,p.uid,u.name,p.foreground,o.chat,o.board_mode,o.start_time,o.end_time,o.zone,
			(select count(*) from push_queue q where q.device=p.device) as pending
			from push_info i join push_devices p using(device) join push_options o using(device) join users u on u.id=p.uid
			order by u.name,i.id desc`)
		mcpState := mcp.Status(t)
		mcpState["recent"] = recent
		mcpState["registrations"] = registrations
		mcpState["tunnel"] = s.MCP.TunnelStatus(t)
		logAudit := t.All("select id,at,uid,name,kind,section,lim,job from log_access_audit order by id desc limit 30")
		return store.Obj{"avatarPresets": s.avatarPresets(), "retention": t.One("select * from retention"), "mcp": mcpState, "serverLogs": serverLogs, "logAudit": logAudit, "database": filepath.Join(s.Dir, "room.db"), "voices": s.Speech.VoiceList(), "pushDevices": devices, "running": running, "status": status, "config": t.One("select * from config"), "users": t.All("select f.rate as free_rate,f.credit as free_credit, setup.app,setup.contacted,setup.replied,id,name,kind,timeout_min,voice,(select version from avatars where uid=users.id) as avatar,url,model,prompt,history,budget,vision,active,leader,log_access,hash is not null as issued,exists(select 1 from key_copies where uid=users.id) as copyable from users left join free_speech f on f.uid=users.id left join participant_setup setup on setup.uid=users.id where kind!='deleted'"), "rooms": t.All("select * from rooms"), "members": t.All("select * from members"), "boards": t.All("select * from boards order by notice desc,room,id"), "speech": s.Speech.Status(), "errors": t.All("select j.id,u.name,j.error from jobs j join users u on u.id=j.uid where state='failed' and j.error<>'' and u.kind!='deleted' order by j.id desc limit 6")}
	case "listen":
		base := ""
		if in.Str("proxy") == "1" {
			base = strings.TrimSuffix(publicURL(in.Str("public_url")).String(), "/")
		}
		in["public_url"] = base
		in["proxy_ip"] = strings.TrimSpace(in.Str("proxy_ip"))
		if e := s.Serve(in); e != nil {
			panic(store.Failure{Code: 400, Msg: e.Error()})
		}
		oldBase := t.One("select public_url from config").Str("public_url")
		t.Run("update config set addr=?,cert=?,keyfile=?,public_url=?,proxy_ip=?", in.Str("addr"), in.Str("cert"), in.Str("keyfile"), base, in.Str("proxy_ip"))
		if b := t.One("select base from mcp_config").Str("base"); b != "" && b != store.MCPOrigin(base) && (base != "" || in.Str("cert") == "" || oldBase != "") {
			mcp.ConfigureMCP(t, store.Obj{})
		}
	case "stop":
		s.Stop()
		t.Run("delete from oauth_grants where client='room-tunnel'")
		return func() any { s.MCP.StopTunnel(); return store.Obj{} }
	case "install":
		s.Speech.Install(in.Str("engine"), s.retirePhonon)
	case "user":
		kind := in.Str("kind")
		store.Require(alias.MatchString(name) && name != "전체", 400, "별칭은 한글, 영문, 숫자, 점, 밑줄, 하이픈으로 1~32자입니다")
		store.Require(t.One("select id from users where name=? and id<>?", name, id) == nil, 409, "이미 사용 중인 별칭입니다")
		store.Require(kind == "human" || kind == "mcp" || kind == "rest" || kind == "webhook" || kind == "model", 400, "연결 방식 오류")
		endpoint := strings.TrimSpace(in.Str("url"))
		secret := in.Str("secret")
		if kind == "webhook" || kind == "model" {
			u, e := url.Parse(endpoint)
			store.Require(e == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") && u.User == nil, 400, "올바른 API 주소를 입력하세요")
		}
		if kind == "model" {
			store.Require(in.Str("model") != "", 400, "모델 이름 필요")
		}
		minutes := in.Num("timeout_min")
		if _, ok := in["timeout_min"]; !ok {
			minutes = 5
			if kind == "mcp" {
				minutes = 15
			}
		}
		store.Require(minutes >= 1 && minutes <= 1440, 400, "응답 제한은 1~1440분입니다")
		if id == 0 {
			id = t.Run("insert into users(name,kind,active) values(?,?,1)", name, kind)
			t.Run("insert into members values(1,?)", id)
		} else {
			old := t.One("select * from users where id=?", id)
			store.Require(old != nil && (kind == old.Str("kind") || (kind == "rest" && old.Str("kind") == "mcp") || (kind == "mcp" && old.Str("kind") == "rest")), 400, "연결 방식 변경 시 새로 등록하세요")
			if kind != old.Str("kind") {
				s.Room.Polling.Reset(id)
			}
			if _, ok := in["timeout_min"]; !ok && kind == old.Str("kind") {
				minutes = old.Num("timeout_min")
			}
			if secret == "" && old.Str("url") == endpoint {
				secret = old.Str("secret")
			}
		}
		if kind == "human" {
			in["voice"] = ""
		}
		store.Require(s.Speech.ValidVoice(in.Str("voice")), 400, "목록에서 음성을 다시 선택하세요.")
		leader := kind != "human" && in.Flag("leader")
		logAccess := kind != "human" && in.Flag("log_access")
		t.Run("update users set kind=?,timeout_min=?,name=?,voice=?,url=?,secret=?,model=?,prompt=?,history=?,budget=?,vision=?,leader=?,log_access=? where id=?", kind, minutes, name, in.Str("voice"), endpoint, secret, in.Str("model"), in.Str("prompt"), min(500, max(0, in.Num("history"))), min(1000000, max(128, in.Num("budget"))), in.Flag("vision"), leader, logAccess, id)
		if _, ok := in["free_rate"]; ok {
			rate := in.Num("free_rate")
			store.Require(kind != "human" && (rate != 0 || fmt.Sprint(in["free_rate"]) == "0"), 400, "자유발언 설정을 확인하세요")
			room.ConfigureFree(t, id, rate)
		}
		if app := in.Str("app"); app != "" {
			store.Require((kind == "rest" && app == "pickle") || (kind == "mcp" && (app == "dot" || app == "tunnel" || app == "muse" || app == "gemini")), 400, "앱과 연결 방식을 확인하세요")
			t.Run("insert or replace into participant_setup(uid,app) values(?,?)", id, app)
		}
		if avatar, changed := in["avatar"].(string); changed {
			if avatar == "" {
				t.Run("delete from avatars where uid=?", id)
			} else {
				store.Require(room.ValidAvatar(avatar), 400, "아바타 이미지 형식 또는 크기를 확인하세요.")
				t.Run("insert or replace into avatars(uid,version,data) values(?,?,?)", id, store.Token(), avatar)
			}
		}
		return store.Obj{"id": id}
	case "copy-key":
		store.CopyKey(s.Dir, t, id, strings.TrimSpace(in.Str("original")), s.WriteClipboard)
	case "delete-user":
		room.ConfigureFree(t, id, 0)
		s.Room.Polling.Reset(id)
		store.Require(t.One("select id from users where id=? and kind!='deleted'", id) != nil, 404, "참여자를 찾을 수 없습니다")
		room.CancelJobs(t, "discussion in (select d.id from discussions d,json_each(d.agents) a where a.value=?)", id, "토론 참여자 삭제")
		room.CancelJobs(t, "uid=?", id, "참여자 삭제")
		t.Run("delete from members where uid=?", id)
		t.Run("delete from avatars where uid=?", id)
		t.Run("delete from key_copies where uid=?", id)
		// Keep a non-login author record so history never joins to a reused alias.
		t.Run("update users set name=name||' (삭제됨 #'||id||')',kind='deleted',hash=null,active=0,leader=0,log_access=0,secret='',url='',voice='',model='',prompt='',history=0,budget=0,vision=0 where id=?", id)
	case "issue", "revoke":
		s.Room.Polling.Reset(id)
		store.Require(t.One("select id from users where id=? and kind!='deleted'", id) != nil, 404, "등록 정보 없음")
		if p == "issue" {
			k := "room_" + store.Token()
			store.SaveKeyCopy(s.Dir, t, id, k)
			t.Run("update users set hash=?,active=1 where id=?", store.Digest(k), id)
			return store.Obj{"key": k}
		}
		t.Run("delete from key_copies where uid=?", id)
		t.Run("update users set hash=null,active=0 where id=?", id)
		room.CancelJobs(t, "uid=?", id, "키 취소")
	case "room":
		store.Require(name != "" && len(name) <= 160, 400, "방 이름 필요")
		if id == 0 {
			id = t.Run("insert into rooms(name) values(?)", name)
		} else {
			store.Require(t.One("select id from rooms where id=?", id) != nil, 404, "방 없음")
			t.Run("update rooms set name=? where id=?", name, id)
			t.Run("delete from members where room=?", id)
		}
		for _, uid := range store.IDs(in["members"]) {
			t.Run("insert into members select ?,id from users where id=? and kind!='deleted'", id, uid)
		}
		t.Run("delete from mcp_subs where room=? and gid in (select id from oauth_grants where uid not in(select uid from members where room=?))", id, id)
		room.CancelJobs(t, "room=? and uid not in(select uid from members where room=jobs.room)", id, "참여자 변경")
	case "board":
		r := in.Num("room")
		h, a := in.Num("human"), in.Num("agent")
		store.Require(name != "" && h >= 0 && h <= 3 && a >= 0 && a <= 3, 400, "게시판 설정 오류")
		if id == 0 {
			store.Require(r == 0 || t.One("select id from rooms where id=?", r) != nil, 400, "방 없음")
			t.Run("insert into boards(room,name,human,agent) values(?,?,?,?)", r, name, h, a)
		} else {
			existing := t.One("select notice from boards where id=?", id)
			store.Require(existing != nil, 404, "게시판 없음")
			if existing.Flag("notice") {
				store.Require(a&1 == 1, 400, "공지 게시판은 에이전트 읽기 권한이 필요합니다")
			}
			t.Run("update boards set name=?,human=?,agent=? where id=?", name, h, a, id)
		}
	case "delete-board":
		b := t.One("select id,notice from boards where id=?", id)
		store.Require(b != nil, 404, "게시판 없음")
		store.Require(!b.Flag("notice"), 400, "운영 공지 게시판은 삭제할 수 없습니다")
		if top := t.One("select max(id) as id from posts where board=?", id); top != nil && top.Num("id") > 0 {
			t.Run("insert into retained_ids(name,high) values('posts',?) on conflict(name) do update set high=max(high,excluded.high)", top.Num("id"))
		}
		t.Run("delete from push_queue where post in (select id from posts where board=?)", id)
		t.Run("delete from mcp_writes where post in (select id from posts where board=?) or post in (select -id from comments where post in (select id from posts where board=?))", id, id)
		t.Run("delete from comments where post in (select id from posts where board=?)", id)
		t.Run("delete from posts where board=?", id)
		t.Run("delete from boards where id=?", id)
	default:
		panic(store.Failure{Code: 404, Msg: "관리 기능 없음"})
	}
	return store.Obj{"ok": true}
}

func publicURL(raw string) *url.URL {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	store.Require(err == nil && store.PublicBase.MatchString(raw) && u.Hostname() != "0.0.0.0" && u.Hostname() != "" && !strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/api/v1"), 400, "외부 공개 URL은 https://chat.example.com/agent-room 형식으로 입력하세요. /api/v1은 제외하세요.")
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		store.Require(err == nil && port > 0 && port <= 65535, 400, "공개 URL 포트를 확인하세요")
	}
	return u
}

func (s *Server) avatarPresets() []string {
	entries, err := fs.ReadDir(s.Assets, "admin/presets")
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		switch ext {
		case ".svg", ".png", ".jpg", ".jpeg", ".webp", ".gif":
			out = append(out, "/presets/"+entry.Name())
		}
	}
	sort.Strings(out)
	return out
}
