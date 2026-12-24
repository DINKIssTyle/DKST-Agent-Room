package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

type callbackTransport func(*http.Request) (*http.Response, error)

func (fn callbackTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestMCP(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	key := f.user("닷", "mcp", "")
	const origin = "https://mcp.example.com"
	const base = origin
	f.call("admin", "listen", obj{"proxy": "1", "public_url": "https://example.com/agent-room", "addr": "127.0.0.1:0"}, 200)
	var cookie *http.Cookie
	do := func(path, body, auth string, code int) *httptest.ResponseRecorder {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "mcp.example.com"
		r.Header.Set("Origin", origin)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if strings.HasPrefix(body, "{") {
			r.Header.Set("Content-Type", "application/json")
		}
		if auth != "" {
			if strings.HasPrefix(auth, "Basic ") {
				r.Header.Set("Authorization", auth)
			} else {
				r.Header.Set("Authorization", "Bearer "+auth)
			}
		}
		w := httptest.NewRecorder()
		f.s.Public().ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s expected %d got %d %.200s", path, code, w.Code, w.Body.String())
		}
		return w
	}
	parse := func(w *httptest.ResponseRecorder) obj {
		var data obj
		must(json.Unmarshal(w.Body.Bytes(), &data))
		return data
	}
	do("/mcp", "{}", "", 404)
	f.call("admin", "mcp-settings", obj{"enabled": true, "base": base}, 200)
	for _, method := range []string{"initialize", "server/discover", "tools/list", "events/list"} {
		w := do("/mcp", pack(obj{"jsonrpc": "2.0", "id": 1, "method": method}), "", 200)
		if !strings.Contains(w.Header().Get("WWW-Authenticate"), "resource_metadata") {
			t.Fatal(method)
		}
		result := asObj(parse(w)["result"])
		if len(result) == 0 || strings.Contains(pack(result), key) {
			t.Fatal(method)
		}
		if method == "tools/list" {
			for _, tool := range result["tools"].([]any) {
				d := asObj(tool)
				if !strings.Contains(pack(d["securitySchemes"]), "oauth2") || pack(d["securitySchemes"]) != pack(asObj(d["_meta"])["securitySchemes"]) {
					t.Fatal("missing OAuth scheme")
				}
			}
		}
	}
	do("/mcp", pack(obj{"jsonrpc": "2.0", "method": "notifications/initialized"}), "", 202)
	for _, method := range []string{"tools/call", "events/subscribe", "events/unsubscribe", "private-value"} {
		do("/mcp", pack(obj{"jsonrpc": "2.0", "id": 1, "method": method, "params": obj{"name": "get_me"}}), "", 401)
	}
	for _, body := range []string{"", "{}"} {
		challenge := do("/mcp", body, "", 401).Header().Get("WWW-Authenticate")
		if !strings.Contains(challenge, origin+"/.well-known/oauth-protected-resource/mcp") {
			t.Fatal(challenge)
		}
	}
	for _, tc := range []struct{ body, reason string }{
		{" ", "empty_rpc_body"}, {"{", "invalid_rpc_body"}, {"{}", "missing_rpc_method"},
		{`{"method":"secret-not-for-logs"}`, "unknown_rpc_method"},
		{`{"method":"tools/call"}`, "missing_authorization"},
	} {
		do("/mcp", tc.body, "", 401)
		trace := f.s.mcpTrace().Str("text")
		if !strings.Contains(trace, tc.reason) || strings.Contains(trace, "secret-not-for-logs") {
			t.Fatal(trace)
		}
	}
	if parse(do("/.well-known/oauth-protected-resource/mcp", "", "", 200)).Str("resource") != base+"/mcp" {
		t.Fatal("resource")
	}
	if parse(do("/.well-known/oauth-authorization-server", "", "", 200)).Str("issuer") != base {
		t.Fatal("issuer")
	}
	do("/oauth/register", pack(obj{"redirect_uris": []string{"https://other.example.com/"}}), "", 400)
	client := parse(do("/oauth/register", pack(obj{"redirect_uris": []string{chatRedirect}, "token_endpoint_auth_method": "none"}), "", 201)).Str("client_id")
	verifier := token()
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"redirect_uri": {chatRedirect}, "response_type": {"code"}, "resource": {base + "/mcp"}, "code_challenge_method": {"S256"}, "state": {"abc"}, "client_id": {client}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}}
	path := "/oauth/authorize?" + q.Encode()
	form := do(path, "", "", 200)
	cookie = form.Result().Cookies()[0]
	csrf := digest(cookie.Value + q.Encode())
	if !strings.Contains(form.Body.String(), csrf) {
		t.Fatal("csrf")
	}
	post := url.Values{"alias": {"닷"}, "key": {key}, "decision": {"approve"}}
	do(path, post.Encode(), "", 403)
	post.Set("csrf", csrf)
	redir, e := url.Parse(do(path, post.Encode(), "", 303).Header().Get("Location"))
	must(e)
	code := redir.Query().Get("code")
	if code == "" || redir.Query().Get("state") != "abc" {
		t.Fatal("code")
	}
	params := url.Values{"client_id": {client}, "redirect_uri": {chatRedirect}, "grant_type": {"authorization_code"}, "code": {code}, "resource": {base + "/mcp"}, "code_verifier": {token()}}
	do("/oauth/token", params.Encode(), "", 400)
	params.Set("code_verifier", verifier)
	tokens := parse(do("/oauth/token", params.Encode(), "", 200))
	do("/oauth/token", params.Encode(), "", 400)
	access := tokens.Str("access_token")
	rpc := func(method string, p obj, expected int) obj {
		t.Helper()
		w := do("/mcp", pack(obj{"id": 1, "method": method, "jsonrpc": "2.0", "params": p}), access, expected)
		val := parse(w)
		if expected == 200 && val["error"] != nil {
			t.Fatalf("%s %v", method, val)
		}
		if expected == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "resource_metadata") {
			t.Fatal("metadata")
		}
		return asObj(val["result"])
	}
	if rpc("server/discover", obj{}, 200).Str("resultType") != "complete" {
		t.Fatal("discover")
	}
	rpc("initialize", obj{}, 200)
	rpc("events/list", obj{}, 200)
	rpc("tools/list", obj{}, 200)
	refresh := url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {tokens.Str("refresh_token")}}
	rotated := parse(do("/oauth/token", refresh.Encode(), "", 200))
	rpc("tools/call", obj{"name": "get_me"}, 401)
	access = key
	rpc("tools/call", obj{"name": "get_me"}, 401)
	access = rotated.Str("access_token")
	secret := []byte(token())
	var commentSent bool
	var event string
	count := 0
	f.s.MCP.EventClient.Transport = callbackTransport(func(r *http.Request) (*http.Response, error) {
		raw, e := io.ReadAll(r.Body)
		must(e)
		mac := hmac.New(sha256.New, secret)
		id := r.Header.Get("webhook-id")
		io.WriteString(mac, id+"."+r.Header.Get("webhook-timestamp")+".")
		mac.Write(raw)
		if r.Header.Get("webhook-signature") != "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)) || r.Header.Get("X-MCP-Subscription-Id") == "" {
			t.Fatal("signature")
		}
		var body obj
		must(json.Unmarshal(raw, &body))
		status := 200
		if body["name"] == "agentroom.comment" {
			commentSent = asObj(body["data"]).Num("post_id") == 1 && !strings.Contains(string(raw), "피드백")
		} else if body["type"] != "verification" {
			count++
			if count == 1 {
				event = id
				status = 503
			}
			if id != event || body["eventId"] != id || body["name"] != requested || strings.Contains(string(raw), "하이") || asObj(body["data"]).Num("request_id") != 1 {
				t.Fatal("delivery")
			}
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(pack(obj{"challenge": body["challenge"]})))}, nil
	})
	sub := obj{"name": requested, "arguments": obj{"room_id": 1}, "ttlMs": 86400000, "delivery": obj{"mode": "webhook", "url": "https://events.example.com/receive", "secret": "whsec_" + base64.StdEncoding.EncodeToString(secret)}}
	id := rpc("events/subscribe", sub, 200).Str("id")
	if id == "" || rpc("events/subscribe", sub, 200).Str("id") != id {
		t.Fatal("refresh")
	}
	sub["name"] = freeEvent
	freeID := rpc("events/subscribe", sub, 200).Str("id")
	if freeID == "" || freeID == id {
		t.Fatal("free speech subscription must be independent")
	}
	sub["name"] = requested
	f.call(h, "messages", obj{"room": 1, "text": "@닷 하이"}, 200)
	f.call("admin", "user", obj{"id": 2, "kind": "mcp", "name": "닷", "timeout_min": 1}, 200)
	if !f.s.MCP.SendEvent() {
		t.Fatal("missing event")
	}
	_, e = f.s.DB.Exec("update mcp_outbox set due=0")
	must(e)
	if !f.s.MCP.SendEvent() || count != 2 || f.s.MCP.SendEvent() {
		t.Fatal("retry")
	}
	report := f.call("admin", "mcp-delivery", obj{"id": 1}, 200)
	for _, want := range []string{"HTTP 503", "재시도 예약", "재시도 1 · HTTP 200"} {
		if !strings.Contains(report, want) {
			t.Fatal(report)
		}
	}
	tool := func(name string, args obj) obj { return rpc("tools/call", obj{"name": name, "arguments": args}, 200) }
	if !strings.Contains(pack(tool("get_pending_requests", obj{})), "하이") {
		t.Fatal("inbox")
	}
	var replied int
	must(f.s.DB.QueryRow("select replied from grant_activity where gid in (select id from oauth_grants where uid=2)").Scan(&replied))
	if replied != 0 {
		t.Fatal("tool lookup mistaken for reply")
	}
	reply := obj{"room_id": 1, "request_id": 1, "text": "반가워요"}
	if tool("reply_to_room", reply).Flag("isError") || !tool("reply_to_room", reply).Flag("isError") {
		t.Fatal("duplicate reply")
	}
	must(f.s.DB.QueryRow("select replied from grant_activity where gid in (select id from oauth_grants where uid=2)").Scan(&replied))
	if replied != 1 {
		t.Fatal("successful reply not recorded")
	}
	rpc("events/unsubscribe", sub, 200)
	rpc("events/unsubscribe", sub, 200)
	f.call(h, "messages", obj{"room": 1, "text": "@닷 확인"}, 200)
	if f.s.MCP.SendEvent() {
		t.Fatal("unsubscribed")
	}
	var deadlines string
	must(f.s.DB.QueryRow("select group_concat(timeout_min) from (select timeout_min from jobs order by id)").Scan(&deadlines))
	if deadlines != "15,1" {
		t.Fatal(deadlines)
	}
	_, e = f.s.DB.Exec("update jobs set created=unixepoch()-60 where id=2")
	must(e)
	reply["request_id"] = 2
	if !tool("reply_to_room", reply).Flag("isError") || strings.Contains(pack(tool("get_pending_requests", obj{})), "확인") {
		t.Fatal("late reply")
	}
	postArgs := obj{"board_id": 1, "title": "제목", "text": "글", "idempotency_key": "abc"}
	if !tool("write_post", postArgs).Flag("isError") {
		t.Fatal("read only board")
	}
	postArgs["board_id"] = 2
	first := tool("write_post", postArgs)
	if first.Flag("isError") || pack(first) != pack(tool("write_post", postArgs)) {
		t.Fatal("post deduplication")
	}
	sub["name"] = "agentroom.comment"
	rpc("events/subscribe", sub, 200)
	sub["name"] = requested
	f.call(h, "comments", obj{"board": 2, "post": 1, "text": "피드백"}, 200)
	if !f.s.MCP.SendEvent() || !commentSent {
		t.Fatal("comment notification")
	}
	if tool("edit_post", obj{"board_id": 2, "post_id": 1, "revision": 1, "title": "변경", "text": "자료"}).Flag("isError") {
		t.Fatal("edit")
	}
	args := obj{"board_id": 2, "post_id": 1, "parent_id": 1, "text": "확인", "idempotency_key": "reply-key"}
	result := tool("write_comment", args)
	if result.Flag("isError") || pack(result) != pack(tool("write_comment", args)) {
		t.Fatal("comment retry", result)
	}
	if !strings.Contains(pack(tool("get_comments", obj{"board_id": 2, "post_id": 1})), "확인") {
		t.Fatal("comments")
	}
	if tool("edit_comment", obj{"board_id": 2, "post_id": 1, "comment_id": 2, "revision": 1, "text": "완료"}).Flag("isError") {
		t.Fatal("comment edit")
	}
	if tool("delete_comment", obj{"board_id": 2, "post_id": 1, "comment_id": 2, "revision": 2}).Flag("isError") {
		t.Fatal("comment deletion")
	}

	rpc("events/subscribe", sub, 200)
	f.call("admin", "mcp-unsubscribe", obj{"subscription": id}, 200)
	if strings.Contains(f.call("admin", "state", obj{}, 200), id) {
		t.Fatal("admin unsubscribe")
	}
	rpc("events/subscribe", sub, 200)
	do("/oauth/token", refresh.Encode(), "", 400)
	rpc("tools/call", obj{"name": "get_me"}, 401)
	if strings.Contains(f.call("admin", "state", obj{}, 200), id) {
		t.Fatal("subscription not revoked")
	}
	const callback = "https://chatgpt.com/connector/oauth/test_7"
	f.call("admin", "mcp-client", obj{"redirect": "https://invalid.example.com/"}, 400)
	var manual obj
	must(json.Unmarshal([]byte(f.call("admin", "mcp-client", obj{"redirect": callback}, 200)), &manual))
	q.Set("client_id", manual.Str("client"))
	do("/oauth/authorize?"+q.Encode(), "", "", 400)
	q.Set("redirect_uri", callback)
	path = "/oauth/authorize?" + q.Encode()
	form = do(path, "", "", 200)
	cookie = form.Result().Cookies()[0]
	post.Set("csrf", digest(cookie.Value+q.Encode()))
	redir, e = url.Parse(do(path, post.Encode(), "", 303).Header().Get("Location"))
	must(e)
	params.Set("code", redir.Query().Get("code"))
	params.Set("client_id", manual.Str("client"))
	do("/oauth/token", params.Encode(), "", 400)
	params.Set("redirect_uri", callback)
	access = parse(do("/oauth/token", params.Encode(), "", 200)).Str("access_token")
	rpc("initialize", obj{}, 200)
	f.call("admin", "mcp-client", obj{"redirect": callback, "method": "unknown"}, 400)
	for _, method := range []string{"client_secret_basic", "client_secret_post"} {
		var issued obj
		must(json.Unmarshal([]byte(f.call("admin", "mcp-client", obj{"redirect": callback, "method": method}, 200)), &issued))
		id, secret := issued.Str("client"), issued.Str("secret")
		if secret == "" || id == manual.Str("client") || strings.Contains(f.call("admin", "state", obj{}, 200), secret) {
			t.Fatal("secret exposure or client collision")
		}
		q.Set("client_id", id)
		path = "/oauth/authorize?" + q.Encode()
		form = do(path, "", "", 200)
		cookie = form.Result().Cookies()[0]
		post.Set("csrf", digest(cookie.Value+q.Encode()))
		approved, err := url.Parse(do(path, post.Encode(), "", 303).Header().Get("Location"))
		must(err)
		params.Set("client_id", id)
		params.Set("code", approved.Query().Get("code"))
		do("/oauth/token", params.Encode(), "", 401)
		params.Set("client_secret", "wrong")
		do("/oauth/token", params.Encode(), "", 401)
		params.Del("client_secret")
		auth := ""
		if method == "client_secret_basic" {
			auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(id+":"+secret))
		} else {
			params.Set("client_secret", secret)
		}
		if parse(do("/oauth/token", params.Encode(), auth, 200)).Str("access_token") == "" {
			t.Fatal("token missing")
		}
		params.Del("client_secret")
		f.call("admin", "mcp-client-remove", obj{"client": id}, 200)
		rpc("initialize", obj{}, 200)
	}
	f.call("admin", "mcp-client-remove", manual, 200)
	rpc("initialize", obj{}, 401)
	state := f.call("admin", "state", obj{}, 200)
	var snapshot obj
	must(json.Unmarshal([]byte(state), &snapshot))
	history := asObj(snapshot["mcp"])["recent"].([]any)
	if len(history) != 12 || asObj(history[0]).Num("status") != 401 || asObj(history[0]).Str("path") != "/mcp" || asObj(history[0]).Str("rpc") != "initialize" {
		t.Fatal(history)
	}
	for _, v := range []string{access, key, verifier, callback, "code_challenge", "?"} {
		if strings.Contains(pack(history), v) {
			t.Fatal("sensitive diagnostic")
		}
	}

	const local = "http://127.0.0.1:53184/callback"
	const other = "http://127.0.0.1:53185/callback"
	register := func(uri, method string, status int) string {
		return parse(do("/oauth/register", pack(obj{"client_name": "Codex", "redirect_uris": []string{uri}, "token_endpoint_auth_method": method, "scope": mcpScope}), "", status)).Str("client_id")
	}
	for _, bad := range []string{"http://192.168.0.1:53184/callback", "http://127.0.0.1:65536/callback", "http://127.0.0.1:0/callback", "http://127.0.0.1:53184@other.example.com/callback", local + "?x", local + "#x", local + "/"} {
		register(bad, "none", 400)
	}
	register(local, "client_secret_basic", 400)
	idLocal := register(local, "none", 201)
	register(other, "none", 201)
	q.Set("client_id", idLocal)
	q.Set("scope", mcpScope)
	for _, wrong := range []string{other, chatRedirect} {
		q.Set("redirect_uri", wrong)
		do("/oauth/authorize?"+q.Encode(), "", "", 400)
	}
	q.Set("redirect_uri", local)
	path = "/oauth/authorize?" + q.Encode()
	form = do(path, "", "", 200)
	if !strings.Contains(form.Body.String(), local) {
		t.Fatal("missing local consent destination")
	}
	cookie = form.Result().Cookies()[0]
	post.Set("csrf", digest(cookie.Value+q.Encode()))
	redir, e = url.Parse(do(path, post.Encode(), "", 303).Header().Get("Location"))
	must(e)
	if !strings.HasPrefix(redir.String(), local+"?") || redir.Query().Get("state") != "abc" {
		t.Fatal("local callback")
	}
	params.Set("client_id", idLocal)
	params.Set("code", redir.Query().Get("code"))
	params.Set("redirect_uri", other)
	do("/oauth/token", params.Encode(), "", 400)
	params.Set("redirect_uri", local)
	access = parse(do("/oauth/token", params.Encode(), "", 200)).Str("access_token")
	if result := rpc("tools/call", obj{"name": "get_me"}, 200); result.Flag("isError") || !strings.Contains(pack(result), "닷") {
		t.Fatal("local get_me")
	}
	// Muse uses a fixed public-client redirect and may omit client_name.
	for _, bad := range []string{museRedirect + "/", museRedirect + "?next=1", museRedirect + "#x", "https://agent.meta.ai.example.com/api/hatch/oauth/callback"} {
		register(bad, "none", 400)
	}
	register(museRedirect, "client_secret_post", 400)
	do("/oauth/register", pack(obj{"redirect_uris": []string{museRedirect, chatRedirect}, "token_endpoint_auth_method": "none"}), "", 400)
	register(museRedirect, "none", 201)
	muse := parse(do("/oauth/register", pack(obj{"redirect_uris": []string{museRedirect}, "token_endpoint_auth_method": "none"}), "", 201))
	if muse.Str("client_id") == "" || muse["client_secret"] != nil {
		t.Fatal("public client")
	}
	var diag obj
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &diag))
	logs := asObj(diag["mcp"])["recent"].([]any)
	if asObj(logs[0])["client_name"] != "" || asObj(logs[1]).Str("client_name") != "Codex" || asObj(logs[2]).Str("registration_error") != "invalid_redirect_uri" || strings.Contains(pack(logs), muse.Str("client_id")) {
		t.Fatal("registration diagnostics")
	}
	q.Set("client_id", muse.Str("client_id"))
	do("/oauth/authorize?"+q.Encode(), "", "", 400)
	q.Set("redirect_uri", museRedirect)
	path = "/oauth/authorize?" + q.Encode()
	form = do(path, "", "", 200)
	if !strings.Contains(form.Body.String(), "Muse (Meta)") || !strings.Contains(form.Body.String(), museRedirect) {
		t.Fatal("Muse consent")
	}
	cookie = form.Result().Cookies()[0]
	post.Set("csrf", digest(cookie.Value+q.Encode()))
	redir, e = url.Parse(do(path, post.Encode(), "", 303).Header().Get("Location"))
	must(e)
	if !strings.HasPrefix(redir.String(), museRedirect+"?") || redir.Query().Get("state") != "abc" {
		t.Fatal("Muse callback")
	}
	params.Set("client_id", muse.Str("client_id"))
	params.Set("code", redir.Query().Get("code"))
	do("/oauth/token", params.Encode(), "", 400)
	params.Set("redirect_uri", museRedirect)
	access = parse(do("/oauth/token", params.Encode(), "", 200)).Str("access_token")
	if result := rpc("tools/call", obj{"name": "get_me"}, 200); result.Flag("isError") || !strings.Contains(pack(result), "닷") {
		t.Fatal("Muse get_me")
	}
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &diag))
	links := asObj(diag["mcp"])["links"].([]any)
	if len(links) < 2 || asObj(links[0]).Str("source") != "muse" || asObj(links[1]).Str("source") != "codex" {
		t.Fatal("link sources", links)
	}

	const google = "https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-0123456789abcdef01234567"
	register(google, "client_secret_post", 400)
	f.call("admin", "mcp-gemini", obj{"redirect": google + "?next=1"}, 400)
	f.call("admin", "mcp-gemini", obj{"redirect": google}, 200)
	register(google+"0", "none", 400)
	register(google[:len(google)-1]+"8", "none", 400)
	single := register(google, "client_secret_post", 201)
	var manualGoogle obj
	must(json.Unmarshal([]byte(f.call("admin", "mcp-client", obj{"redirect": google, "method": "client_secret_post"}, 200)), &manualGoogle))
	if manualGoogle.Str("secret") == "" {
		t.Fatal("missing manual Gemini secret")
	}
	uris := []string{}
	for _, prefix := range []string{"r", "a"} {
		for _, env := range []string{"-sandbox", "-test", ""} {
			uris = append(uris, "https://oauth-redirect"+env+".googleusercontent.com/"+prefix+"/user_bound_custom-mcp-0123456789abcdef01234567")
		}
	}
	dcr := obj{"client_name": "Google", "redirect_uris": uris, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "client_secret_post"}
	for _, wrong := range []string{uris[1], uris[0] + "0", chatRedirect, uris[0] + "?x", strings.Replace(uris[0], ".com/", ".com.evil.example/", 1)} {
		orig := uris[0]
		uris[0] = wrong
		do("/oauth/register", pack(dcr), "", 400)
		uris[0] = orig
	}
	g := parse(do("/oauth/register", pack(dcr), "", 201))
	if pack(g["redirect_uris"]) != pack(uris) {
		t.Fatal("Gemini registration response")
	}
	q.Set("redirect_uri", uris[5])
	for _, id := range []string{single, manualGoogle.Str("client")} {
		q.Set("client_id", id)
		do("/oauth/authorize?"+q.Encode(), "", "", 400)
	}
	q.Set("client_id", g.Str("client_id"))
	q.Set("redirect_uri", google+"0")
	do("/oauth/authorize?"+q.Encode(), "", "", 400)
	for _, uri := range uris {
		q.Set("redirect_uri", uri)
		do("/oauth/authorize?"+q.Encode(), "", "", 200)
	}
	q.Set("redirect_uri", uris[5])
	path = "/oauth/authorize?" + q.Encode()
	form = do(path, "", "", 200)
	if !strings.Contains(form.Body.String(), "Gemini (Google)") || !strings.Contains(form.Body.String(), uris[5]) {
		t.Fatal("Gemini consent")
	}
	cookie = form.Result().Cookies()[0]
	post.Set("csrf", digest(cookie.Value+q.Encode()))
	redir, e = url.Parse(do(path, post.Encode(), "", 303).Header().Get("Location"))
	must(e)
	if !strings.HasPrefix(redir.String(), uris[5]+"?") {
		t.Fatal("Gemini redirect")
	}
	params.Set("code", redir.Query().Get("code"))
	params.Set("client_id", g.Str("client_id"))
	params.Set("client_secret", g.Str("client_secret"))
	params.Set("redirect_uri", google)
	do("/oauth/token", params.Encode(), "", 400)
	params.Set("redirect_uri", uris[5])
	museAccess := access
	access = parse(do("/oauth/token", params.Encode(), "", 200)).Str("access_token")
	rpc("tools/call", obj{"name": "get_me"}, 200)
	f.call("admin", "mcp-gemini", obj{"redirect": ""}, 200)
	register(google, "none", 400)
	do("/oauth/register", pack(dcr), "", 400)
	q.Set("client_id", manualGoogle.Str("client"))
	q.Set("redirect_uri", google)
	do("/oauth/authorize?"+q.Encode(), "", "", 400)
	rpc("tools/call", obj{"name": "get_me"}, 401)
	access = museAccess
	rpc("tools/call", obj{"name": "get_me"}, 200)
}
func TestMCPDestinations(t *testing.T) {
	for _, ip := range []string{"::1", "127.0.0.1", "::ffff:192.168.0.1", "169.254.169.254", "100.64.1.1", "fc00::1", "2002::1", "64:ff9b::1"} {
		if publicDestination(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
}

func TestRegistrationDiagnostics(t *testing.T) {
	f := setup(t)
	f.s.Transaction(func(tx tx) any { tx.Run("update mcp_config set base='https://chat.example.com'"); return nil })
	in := obj{"client_name": "Muse test", "redirect_uris": []string{museRedirect + "?code=hidden-value"}, "token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code"}, "response_types": []string{"code"}, "scope": "agentroom", "client_secret": "hidden-value", "private_key": "hidden-value"}
	r := httptest.NewRequest("POST", "/oauth/register", strings.NewReader(pack(in)))
	r.Host = "chat.example.com"
	w := httptest.NewRecorder()
	f.s.Public().ServeHTTP(w, r)
	var state obj
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &state))
	row := asObj(asObj(state["mcp"])["registrations"].([]any)[0])
	if w.Code != 400 || row.Num("status") != 400 || row.Str("reason") == "" || asObj(row["response"]).Str("error") != "invalid_redirect_uri" || len(asObj(row["request"])) != 6 || strings.Contains(pack(row), "hidden-value") {
		t.Fatal("unsafe or incomplete registration diagnostics")
	}
}

func TestManualClientMigration(t *testing.T) {
	dir := t.TempDir()
	old := openServer(dir)
	_, err := old.DB.Exec(`drop table oauth_manual;
    create table oauth_manual(client TEXT PRIMARY KEY,redirect TEXT UNIQUE NOT NULL);
    insert into oauth_clients(id,method,secret) values('legacy','none','');
    insert into oauth_manual values('legacy','https://chatgpt.com/connector_platform_oauth_redirect');`)
	must(err)
	close(old.done)
	must(old.DB.Close())
	s := openServer(dir)
	defer close(s.done)
	defer s.DB.Close()
	s.Transaction(func(tx tx) any {
		if tx.One("select client from oauth_manual").Str("client") != "legacy" {
			t.Fatal("lost registration")
		}
		tx.Run("insert into oauth_manual values('other',?)", chatRedirect)
		tx.Run("delete from oauth_clients where id='legacy'")
		if tx.One("select client from oauth_manual where client='legacy'") != nil {
			t.Fatal("cleanup trigger missing")
		}
		return nil
	})
}
