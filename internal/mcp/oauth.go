package mcp

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"dkst/room/internal/store"
)

const ChatRedirect = "https://chatgpt.com/connector_platform_oauth_redirect"
const MuseRedirect = "https://agent.meta.ai/api/hatch/oauth/callback"
const Scope = "agentroom"

var geminiCallback = regexp.MustCompile(`^https://oauth-redirect\.googleusercontent\.com/r/user_bound_custom-mcp-[a-f0-9]{24}$`)

// Google registers both paths on three hosts for the same connector.
func geminiRedirects(primary string) map[string]bool {
	allowed := map[string]bool{}
	if !geminiCallback.MatchString(primary) {
		return allowed
	}
	id := primary[strings.LastIndexByte(primary, '/')+1:]
	for _, env := range []string{"", "-sandbox", "-test"} {
		for _, path := range []string{"/r/", "/a/"} {
			allowed["https://oauth-redirect"+env+".googleusercontent.com"+path+id] = true
		}
	}
	return allowed
}

func matchesGeminiSet(primary string, uris []string) bool {
	allowed := geminiRedirects(primary)
	if len(uris) != 6 || len(uris) != len(allowed) {
		return false
	}
	for _, uri := range uris {
		if !allowed[uri] {
			return false
		}
		delete(allowed, uri)
	}
	return true
}

func ConfigureGemini(t store.Tx, in store.Obj) store.Obj {
	raw, ok := in["redirect"].(string)
	uri := strings.TrimSpace(raw)
	store.Require(ok && (uri == "" || geminiCallback.MatchString(uri)), 400, "Gemini에서 Copy redirect URI로 복사한 주소를 입력하세요.")
	cfg := t.One("select base,gemini from mcp_config")
	store.Require(cfg.Str("base") != "", 400, "공개 MCP 서버를 먼저 켜세요.")
	if old := cfg.Str("gemini"); old != uri {
		if old != "" {
			t.Run("delete from oauth_clients where redirect=?", old)
		}
		t.Run("update mcp_config set gemini=?", uri)
	}
	return store.Obj{"ok": true}
}

var callbackID = regexp.MustCompile(`^https://chatgpt\.com/connector/oauth/[a-zA-Z0-9_-]+$`)
var loopbackRE = regexp.MustCompile(`^http://127\.0\.0\.1:([1-9][0-9]{0,4})/callback$`)

func codexCallback(uri string) bool {
	m := loopbackRE.FindStringSubmatch(uri)
	if m == nil {
		return false
	}
	port, _ := strconv.Atoi(m[1])
	return port <= 65535
}

// Older dynamic registrations used the single configured ChatGPT redirect.
const oauthClientQuery = `coalesce(m.redirect,nullif(c.redirect,''),?) as callback
from oauth_clients c left join oauth_manual m on m.client=c.id where c.id=?`

var verifierRE = regexp.MustCompile(`^[a-zA-Z0-9._~-]{43,128}$`)

func ConfigureMCP(t store.Tx, in store.Obj) store.Obj {
	base := strings.TrimSuffix(strings.TrimSpace(in.Str("base")), "/")
	redirect := strings.TrimSpace(in.Str("redirect"))
	if redirect == "" {
		redirect = ChatRedirect
	}
	store.Require(redirect == ChatRedirect || callbackID.MatchString(redirect), 400, "ChatGPT에 표시된 정확한 리디렉션 URI를 입력하세요.")
	if !in.Flag("enabled") {
		base = ""
	} else {
		u, err := url.Parse(base)
		store.Require(err == nil && store.PublicBase.MatchString(base) && u.Hostname() != "" && u.Path == "", 400, "HTTPS 공개 URL을 입력하세요. /mcp는 자동으로 붙습니다.")
		c := t.One("select * from config")
		store.Require(store.MCPOrigin(c.Str("public_url")) == base || (c.Str("public_url") == "" && c.Str("cert") != "" && u.Path == ""), 400, "MCP 전용 도메인 또는 직접 HTTPS 설정을 확인하세요.")
	}
	old := t.One("select * from mcp_config")
	if old.Str("base") != base || old.Str("redirect") != redirect {
		t.Run("delete from oauth_grants where client<>'room-tunnel'")
		t.Run("delete from oauth_codes")
		t.Run("delete from oauth_clients")
		t.Run("update mcp_config set base=?,redirect=?", base, redirect)
	}
	return store.Obj{"ok": true}
}

// Manually registered clients use mandatory PKCE and a single exact callback.
func ManualClient(t store.Tx, in store.Obj) store.Obj {
	redirect := strings.TrimSpace(in.Str("redirect"))
	cfg := t.One("select base,gemini from mcp_config")
	google := geminiCallback.MatchString(redirect) && redirect == cfg.Str("gemini")
	store.Require(google || redirect == ChatRedirect || callbackID.MatchString(redirect), 400, "등록된 Gemini 주소 또는 ChatGPT 리디렉션 URI를 확인하세요.")
	store.Require(cfg.Str("base") != "", 400, "MCP 서버를 먼저 활성화하세요.")
	method := in.Str("method")
	if google {
		store.Require(method == "client_secret_post", 400, "Gemini는 client_secret_post를 사용하세요.")
	}
	if method == "" {
		method = "none"
	}
	store.Require(method == "none" || method == "client_secret_basic" || method == "client_secret_post", 400, "토큰 엔드포인트 인증 방식을 확인하세요.")
	client := store.Token()
	out := store.Obj{"client": client, "method": method}
	hash := ""
	if method == "none" {
		if old := t.One("select client from oauth_manual m join oauth_clients c on c.id=m.client where m.redirect=? and c.method='none'", redirect); old != nil {
			return old
		}
	} else {
		secret := store.Token()
		hash = store.Digest(secret)
		out["secret"] = secret
	}
	t.Run("insert into oauth_clients(id,method,secret,redirect) values(?,?,?,?)", client, method, hash, redirect)
	t.Run("insert into oauth_manual values(?,?)", client, redirect)
	return out
}

func Status(t store.Tx) store.Obj {
	m := t.One("select base,redirect,gemini from mcp_config")
	m["candidate"] = store.MCPOrigin(t.One("select public_url from config").Str("public_url"))
	m["manual"] = t.All("select m.client,m.redirect,c.method from oauth_manual m join oauth_clients c on c.id=m.client order by m.rowid desc")
	m["links"] = t.All(`select g.id,g.uid,u.name,g.created,g.until_at,g.last_used,(select replied from grant_activity where gid=g.id) as replied,
		case
			when c.redirect = ? then 'muse'
			when c.redirect <> '' and c.redirect = ? then 'gemini'
			when m.client is not null then 'manual'
			when c.redirect like 'http://127.0.0.1:%/callback' then 'codex'
			else 'chatgpt'
		end as source
		from oauth_grants g join users u on u.id=g.uid
		left join oauth_clients c on c.id=g.client
		left join oauth_manual m on m.client=g.client
		where g.client<>'room-tunnel' and until_at>unixepoch() order by g.id desc`, MuseRedirect, m.Str("gemini"))
	m["subs"] = t.All(`select s.id,s.gid,s.event_name,s.room,r.name,s.expires,s.last_sent,s.status,(select count(*) from mcp_outbox where sub=s.id) as pending from mcp_subs s left join rooms r on r.id=s.room where s.expires>unixepoch()`)
	return m
}

type mcpResponse struct {
	http.ResponseWriter
	status            int
	rpc               string
	clientName        string
	registrationError string
	errorCode         string
	registration      store.Obj
	reason            string
}

func (w *mcpResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// Keep a bounded projection only. Never retain raw bodies, URI credentials,
// query strings, fragments, or arbitrary nested metadata in diagnostics.
func RegistrationFields(raw json.RawMessage) store.Obj {
	var data map[string]json.RawMessage
	out := store.Obj{}
	if json.Unmarshal(raw, &data) != nil {
		return out
	}
	for _, key := range []string{"client_name", "redirect_uris", "grant_types", "response_types", "scope", "token_endpoint_auth_method"} {
		value, ok := data[key]
		if !ok {
			continue
		}
		var v any
		if json.Unmarshal(value, &v) != nil {
			continue
		}
		clean := func(item any) string {
			str, ok := item.(string)
			if !ok {
				return "[형식 오류]"
			}
			if key == "redirect_uris" {
				u, e := url.Parse(str)
				if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
					return "[주소 생략]"
				}
				if strings.ContainsAny(str, "?#") {
					str = str[:strings.IndexAny(str, "?#")] + " [쿼리·프래그먼트 생략]"
				}
			}
			runes := []rune(strings.Map(func(r rune) rune {
				if !unicode.IsPrint(r) {
					return ' '
				}
				return r
			}, str))
			if len(runes) > 256 {
				return string(runes[:256]) + "…"
			}
			return string(runes)
		}
		if items, ok := v.([]any); ok {
			a := []string{}
			for _, item := range items[:min(len(items), 6)] {
				a = append(a, clean(item))
			}
			if len(items) > 6 {
				a = append(a, "…")
			}
			out[key] = a
		} else {
			out[key] = clean(v)
		}
	}
	return out
}

func (s *Service) Mount(mux *http.ServeMux) {
	for _, path := range []string{"/mcp", "/oauth/authorize", "/oauth/token", "/oauth/register", "/oauth/revoke", "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			started := time.Now()
			response := &mcpResponse{ResponseWriter: w, status: http.StatusOK}
			s.mcpHTTP(response, r)
			// Keep only route metadata and a bounded, untrusted DCR display name.
			method := r.Method
			switch method {
			case "GET", "HEAD", "OPTIONS", "POST", "DELETE":
			default:
				method = "OTHER"
			}
			now := time.Now()
			entry := store.Obj{
				"at":          now.Unix(),
				"at_ms":       now.UnixMilli(),
				"at_utc":      now.UTC().Format("2006-01-02T15:04:05.000Z"),
				"duration_ms": time.Since(started).Milliseconds(),
				"errorCode":   response.errorCode,
				"method":      method,
				"path":        path,
				"status":      response.status,
			}
			if response.status == http.StatusUnauthorized && response.errorCode == "empty_rpc_body" {
				entry["oauth_probe"] = true
			}
			if path == "/mcp" && method == "GET" && response.status == http.StatusMethodNotAllowed {
				entry["note"] = "stateless_post_only"
			}
			if path == "/oauth/register" && method == "POST" {
				entry["client_name"] = response.clientName
				entry["registration_error"] = response.registrationError
			}
			if response.rpc != "" {
				entry["rpc"] = response.rpc
			}
			s.mu.Lock()
			if path == "/oauth/register" && method == "POST" {
				d := store.Obj{"utc": time.Unix(entry["at"].(int64), 0).UTC().Format(time.RFC3339), "status": response.status, "request": response.registration}
				if response.registrationError != "" {
					d["response"] = store.Obj{"error": response.registrationError}
				}
				if response.reason != "" {
					d["reason"] = response.reason
				}
				s.recentDCR = append([]store.Obj{d}, s.recentDCR[:min(11, len(s.recentDCR))]...)
			}
			s.recentMCP = append([]store.Obj{entry}, s.recentMCP[:min(255, len(s.recentMCP))]...)
			s.mu.Unlock()
		})
	}
}

func (s *Service) mcpHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	defer func() {
		if e := recover(); e != nil {
			if f, ok := e.(store.Failure); ok {
				if log, ok := w.(*mcpResponse); ok {
					switch f.Msg {
					case "invalid_redirect_uri", "invalid_client_metadata", "temporarily_unavailable", "invalid_token", "invalid_request", "invalid_client", "invalid_target", "invalid_scope", "invalid_grant":
						log.errorCode = f.Msg
					}
				}
				if log, ok := w.(*mcpResponse); ok && r.URL.Path == "/oauth/register" {
					switch f.Msg {
					case "invalid_redirect_uri", "invalid_client_metadata", "temporarily_unavailable":
						log.registrationError = f.Msg
					}
				}
				store.WriteJSON(w, f.Code, store.Obj{"error": f.Msg})
			} else {
				store.WriteJSON(w, 500, store.Obj{"error": "server_error"})
			}
		}
	}()
	cfg := store.Transaction(s.db, func(t store.Tx) any { return t.One("select * from mcp_config") }).(store.Obj)
	base, redirect := cfg.Str("base"), cfg.Str("redirect")
	if base == "" {
		http.NotFound(w, r)
		return
	}
	// Only a request addressed to the configured issuer may enter OAuth or MCP.
	host := strings.TrimSuffix(r.Host, ":443")
	if !strings.EqualFold("https://"+host, strings.TrimSuffix(base, ":443")) {
		http.NotFound(w, r)
		return
	}
	resource := base + "/mcp"
	if r.URL.Path == "/mcp" {
		s.handleRPC(w, r, base)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/.well-known/") {
		store.Require(r.Method == "GET" || r.Method == "HEAD", 405, "invalid_request")
		if r.URL.Path == "/.well-known/oauth-authorization-server" {
			store.WriteJSON(w, 200, store.Obj{"issuer": base, "authorization_endpoint": base + "/oauth/authorize", "token_endpoint": base + "/oauth/token", "registration_endpoint": base + "/oauth/register", "revocation_endpoint": base + "/oauth/revoke", "authorization_response_iss_parameter_supported": true, "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"none", "client_secret_basic", "client_secret_post"}, "code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{Scope}})
		} else {
			store.WriteJSON(w, 200, store.Obj{"resource": resource, "authorization_servers": []string{base}, "scopes_supported": []string{Scope}, "bearer_methods_supported": []string{"header"}})
		}
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	if r.URL.Path == "/oauth/authorize" {
		s.authorize(w, r, base, redirect)
		return
	}
	store.Require(r.Method == "POST", 405, "invalid_request")
	if r.URL.Path == "/oauth/register" {
		var in struct {
			Name     string   `json:"client_name"`
			Redirect []string `json:"redirect_uris"`
			Method   string   `json:"token_endpoint_auth_method"`
		}
		var raw json.RawMessage
		err := json.NewDecoder(r.Body).Decode(&raw)
		if err == nil {
			err = json.Unmarshal(raw, &in)
		}
		log, _ := w.(*mcpResponse)
		if log != nil {
			log.registration = RegistrationFields(raw)
		}
		check := func(ok bool, code, reason string) {
			if !ok && log != nil {
				log.reason = reason
			}
			store.Require(ok, 400, code)
		}
		check(err == nil, "invalid_client_metadata", "JSON 형식 또는 필드 자료형 오류")
		if log, ok := w.(*mcpResponse); ok {
			// Names are supplied by the caller and never identify a trusted client.
			name := []rune(strings.Map(func(r rune) rune {
				if !unicode.IsPrint(r) {
					return ' '
				}
				return r
			}, strings.TrimSpace(in.Name)))
			log.clientName = string(name[:min(len(name), 80)])
		}
		uri := cfg.Str("gemini")
		multi := len(in.Redirect) != 1
		if multi {
			check(matchesGeminiSet(uri, in.Redirect), "invalid_redirect_uri", "저장된 Gemini ID의 Google 주소 6개 또는 허용된 단일 주소가 필요합니다.")
		} else {
			uri = in.Redirect[0]
			check(uri == redirect || uri == MuseRedirect || codexCallback(uri) || (uri != "" && uri == cfg.Str("gemini")), "invalid_redirect_uri", "허용된 콜백 주소와 일치하지 않습니다.")
		}
		if uri == MuseRedirect {
			check(in.Method == "none", "invalid_client_metadata", "Muse는 token_endpoint_auth_method에 none을 명시해야 합니다.")
		} else if codexCallback(uri) {
			store.Require(in.Method == "none", 400, "invalid_redirect_uri")
		}
		if in.Method == "" {
			in.Method = "client_secret_basic"
		}
		store.Require(in.Method == "none" || in.Method == "client_secret_post" || in.Method == "client_secret_basic", 400, "invalid_client_metadata")
		client, secret := store.Token(), store.Token()
		out := store.Obj{"client_id": client, "redirect_uris": in.Redirect, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": in.Method, "scope": Scope}
		if in.Method != "none" {
			out["client_secret"] = secret
			out["client_secret_expires_at"] = 0
		}
		store.Transaction(s.db, func(t store.Tx) any {
			store.Require(t.One("select count(*) n from oauth_clients where created>unixepoch()-3600").Num("n") < 100, 429, "temporarily_unavailable")
			current := t.One("select base,gemini from mcp_config")
			store.Require(current.Str("base") == base, 400, "invalid_request")
			if uri == cfg.Str("gemini") {
				check(uri == current.Str("gemini"), "invalid_redirect_uri", "Gemini 주소가 변경되었습니다.")
			}
			t.Run("insert into oauth_clients(id,method,secret,redirect,gemini_set) values(?,?,?,?,?)", client, in.Method, store.Digest(secret), uri, multi)
			return nil
		})
		store.WriteJSON(w, 201, out)
		return
	}
	store.Require(r.ParseForm() == nil, 400, "invalid_request")
	p := r.PostForm
	for _, values := range p {
		store.Require(len(values) == 1, 400, "invalid_request")
	}
	client, secret := p.Get("client_id"), p.Get("client_secret")
	method := "none"
	if name, pass, ok := r.BasicAuth(); ok {
		store.Require(secret == "" && (client == "" || client == name), 400, "invalid_request")
		client, secret, method = name, pass, "client_secret_basic"
	} else if secret != "" {
		method = "client_secret_post"
	}
	result := store.Transaction(s.db, func(t store.Tx) any {
		c := t.One("select method,secret,redirect from oauth_clients where id=?", client)
		store.Require(c != nil && method == c.Str("method") && (method == "none" || subtle.ConstantTimeCompare([]byte(store.Digest(secret)), []byte(c.Str("secret"))) == 1), 401, "invalid_client")
		if r.URL.Path == "/oauth/revoke" {
			h := store.Digest(p.Get("token"))
			t.Run("delete from oauth_grants where client=? and (access=? or refresh=?)", client, h, h)
			return store.Obj{}
		}
		store.Require(p.Get("resource") == resource || (p.Get("grant_type") == "refresh_token" && p.Get("resource") == ""), 400, "invalid_target")
		store.Require(p.Get("scope") == "" || p.Get("scope") == Scope, 400, "invalid_scope")
		access, refresh := store.Token(), store.Token()
		switch p.Get("grant_type") {
		case "authorization_code":
			// Bind each code to the exact callback used at authorization.
			code := store.Digest(p.Get("code") + "\x00" + p.Get("redirect_uri"))
			grant := t.One("select * from oauth_codes where hash=? and client=? and resource=? and expires>unixepoch()", code, client, resource)
			v := p.Get("code_verifier")
			sum := sha256.Sum256([]byte(v))
			store.Require(grant != nil && verifierRE.MatchString(v) && grant.Str("challenge") == base64.RawURLEncoding.EncodeToString(sum[:]), 400, "invalid_grant")
			t.Run("delete from oauth_codes where hash=?", code)
			t.Run("insert into oauth_grants(uid,client,resource,access,refresh,expires,until_at) values(?,?,?,?,?,unixepoch()+3600,unixepoch()+2592000)", grant.Num("uid"), client, resource, store.Digest(access), store.Digest(refresh))
			// Remember a completed approval even after the grant expires or is revoked.
			app := ""
			switch uri := c.Str("redirect"); {
			case uri == ChatRedirect || callbackID.MatchString(uri):
				app = "dot"
			case uri == MuseRedirect:
				app = "muse"
			case uri != "" && uri == cfg.Str("gemini"):
				app = "gemini"
			}
			t.Run("update participant_setup set contacted=1 where uid=? and app=?", grant.Num("uid"), app)
		case "refresh_token":
			h := store.Digest(p.Get("refresh_token"))
			g := t.One("select id from oauth_grants where refresh=? and client=? and resource=? and until_at>unixepoch()", h, client, resource)
			if g == nil {
				t.Run("delete from oauth_grants where client=? and id in(select gid from oauth_used where hash=?)", client, h)
				return nil
			}
			t.Run("insert into oauth_used values(?,?)", h, g.Num("id"))
			t.Run("update oauth_grants set access=?,refresh=?,expires=unixepoch()+3600,until_at=unixepoch()+2592000 where id=?", store.Digest(access), store.Digest(refresh), g.Num("id"))
		default:
			panic(store.Failure{Code: 400, Msg: "unsupported_grant_type"})
		}
		return store.Obj{"access_token": access, "token_type": "Bearer", "expires_in": 3600, "refresh_token": refresh, "scope": Scope}
	})
	store.Require(result != nil, 400, "invalid_grant")
	store.WriteJSON(w, 200, result)
}

var consent = template.Must(template.New("consent").Parse(`<!doctype html><html lang="ko"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Client}} 연결 · DKST Agent Room</title>
<style>body{font:16px/1.6 system-ui;background:#f7f7f8;color:#18181b;padding:6vh 14px}main{max-width:410px;margin:auto;background:white;padding:26px;border-radius:24px}input,button{font:inherit;padding:12px;border-radius:12px;border:1px solid #d4d4d8;width:100%;box-sizing:border-box;margin:6px 0}button{cursor:pointer}button:first-of-type{background:#1d4ed8;color:white}small{color:#71717a;overflow-wrap:anywhere}</style>
<main><strong>DKST Agent Room</strong><h2>{{.Client}} 연결 승인</h2><small>{{.Resource}}</small>
{{if .Gemini}}<p>Gemini에서 직접 시작한 연결만 승인하세요.</p><small>{{.Gemini}}</small>{{end}}
{{if .Muse}}<p>Muse에서 직접 시작한 연결만 승인하세요.</p><small>{{.Muse}}</small>{{end}}
{{if .Local}}<p>이 컴퓨터에서 직접 시작한 Codex 연결만 승인하세요.</p><small>{{.Local}}</small>{{end}}
<p>연결된 앱이 이 에이전트로 참여한 방의 대화와 이미지를 읽고, 전체 요청, 멘션과 토론 알림을 구독하고, 배정된 요청에 답합니다. 게시판은 설정된 읽기·쓰기 권한을 따릅니다.</p>
<form method="post"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label>에이전트 별칭<input name="alias" required maxlength="32"></label><label>에이전트 API 키<input type="password" autocomplete="off" name="key" required></label>
<button name="decision" value="approve">연결 승인</button><button formnovalidate name="decision" value="deny">취소</button></form></main></html>`))

func (s *Service) authorize(w http.ResponseWriter, r *http.Request, base, redirect string) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	p := r.URL.Query()
	for _, v := range p {
		store.Require(len(v) == 1, 400, "invalid_request")
	}
	client := p.Get("client_id")
	var multi bool
	store.Require(s.db.QueryRow("select c.gemini_set,"+oauthClientQuery, redirect, client).Scan(&multi, &redirect) == nil, 400, "invalid_client")
	if multi {
		store.Require(geminiRedirects(redirect)[p.Get("redirect_uri")], 400, "invalid_request")
		redirect = p.Get("redirect_uri")
	}
	challenge := p.Get("code_challenge")
	decoded, err := base64.RawURLEncoding.DecodeString(challenge)
	store.Require(p.Get("redirect_uri") == redirect && p.Get("response_type") == "code" && p.Get("resource") == base+"/mcp" && p.Get("code_challenge_method") == "S256" && err == nil && len(decoded) == 32 && p.Get("state") != "", 400, "invalid_request")
	store.Require(p.Get("scope") == "" || p.Get("scope") == Scope, 400, "invalid_scope")
	// Preserve Origin on same-site form submissions without sharing the URL off-site.
	w.Header().Set("Referrer-Policy", "same-origin")
	const cookie = "__Host-dkst-oauth"
	if r.Method == "GET" {
		nonce := store.Token()
		http.SetCookie(w, &http.Cookie{Name: cookie, Value: nonce, Secure: true, HttpOnly: true, Path: "/", SameSite: http.SameSiteLaxMode, MaxAge: 600})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		data := store.Obj{"Client": "ChatGPT", "Resource": base + "/mcp", "CSRF": store.Digest(nonce + p.Encode())}
		if redirect == MuseRedirect {
			data["Client"] = "Muse (Meta)"
			data["Muse"] = MuseRedirect
		} else if multi || geminiCallback.MatchString(redirect) {
			data["Client"], data["Gemini"] = "Gemini (Google)", redirect
		} else if codexCallback(redirect) {
			data["Client"], data["Local"] = "로컬 앱", redirect
		}
		store.Must(consent.Execute(w, data))
		return
	}
	u, _ := url.Parse(base)
	store.Require(r.Method == "POST" && r.Header.Get("Origin") == "https://"+u.Host && r.ParseForm() == nil, 403, "invalid_request")
	c, e := r.Cookie(cookie)
	store.Require(e == nil && len(c.Value) == 64 && r.PostForm.Get("csrf") == store.Digest(c.Value+p.Encode()), 403, "invalid_request")
	out := url.Values{"iss": {base}, "state": {p.Get("state")}}
	if r.PostForm.Get("decision") == "approve" {
		code := store.Token()
		store.Transaction(s.db, func(t store.Tx) any {
			agent := t.One("select id from users where name=? and hash=? and kind='mcp' and active", strings.TrimSpace(r.PostForm.Get("alias")), store.Digest(strings.TrimSpace(r.PostForm.Get("key"))))
			store.Require(agent != nil, 403, "MCP 에이전트 별칭과 API 키를 확인하세요.")
			store.Require(t.One("select id from oauth_clients where id=?", client) != nil, 400, "invalid_client")
			t.Run("insert into oauth_codes values(?,?,?,?,?,unixepoch()+90)", store.Digest(code+"\x00"+redirect), agent.Num("id"), client, challenge, base+"/mcp")
			return nil
		})
		out.Set("code", code)
	} else {
		out.Set("error", "access_denied")
	}
	http.SetCookie(w, &http.Cookie{Name: cookie, Secure: true, HttpOnly: true, Path: "/", MaxAge: -1})
	http.Redirect(w, r, redirect+"?"+out.Encode(), http.StatusSeeOther)
}

// Only fixed route names, known RPC methods and enumerated errors leave the diagnostic view.
func (s *Service) Trace() store.Obj {
	s.mu.Lock()
	defer s.mu.Unlock()
	end := time.Now().UTC().Truncate(time.Millisecond)
	start := end.Add(-30 * time.Second)
	var b strings.Builder
	fmt.Fprintf(&b, "Agent Room UTC %s to %s\n", start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
	n := 0
	for i := len(s.recentMCP) - 1; i >= 0; i-- {
		r := s.recentMCP[i]
		ms, ok := r["at_ms"].(int64)
		if !ok {
			ms, _ = r["ms"].(int64)
		}
		if ms <= start.UnixMilli() || ms > end.UnixMilli() {
			continue
		}
		if i == 255 {
			b.WriteString("Buffer full, earlier requests may be missing.\n")
		}
		n++
		status := r["status"].(int)
		detail := r.Str("errorCode")
		if detail == "" && status >= 400 {
			detail = http.StatusText(status)
		}
		fmt.Fprintf(&b, "%s %s %s %d %s\n", time.UnixMilli(ms).UTC().Format("15:04:05.000"), r.Str("method"), r.Str("path"), status, strings.TrimSpace(r.Str("rpc")+" "+detail))
	}
	fmt.Fprintf(&b, "Agent Room matches: %d", n)
	return store.Obj{"end": end.Format(time.RFC3339Nano), "text": b.String()}
}
