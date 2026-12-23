package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestDedicatedIssuer(t *testing.T) {
	f := setup(t)
	key := f.user("Friday", "mcp", "")
	const main = "https://example.com/agent-room"
	const alt = "https://mcp.example.com"
	f.call("admin", "listen", obj{"proxy": "1", "public_url": main, "addr": "127.0.0.1:0"}, 200)
	f.call("admin", "mcp-settings", obj{"enabled": true, "base": main}, 400)
	var cookie *http.Cookie
	request := func(origin, path, body, auth string, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = strings.TrimSuffix(strings.TrimPrefix(origin, "https://"), "/agent-room")
		r.Header.Set("X-Forwarded-Host", "mcp.example.com")
		r.Header.Set("Origin", "https://"+r.Host)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if strings.HasPrefix(body, "{") {
			r.Header.Set("Content-Type", "application/json")
		}
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		f.s.Public().ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s want %d got %d", origin, strings.Split(path, "?")[0], status, w.Code)
		}
		return w
	}
	parse := func(w *httptest.ResponseRecorder) obj { var o obj; must(json.Unmarshal(w.Body.Bytes(), &o)); return o }
	const metadata = "/.well-known/oauth-authorization-server"
	request(alt, metadata, "", "", 404)
	f.call("admin", "mcp-settings", obj{"enabled": true, "base": alt}, 200)
	for _, host := range []string{main, "https://other.example.com"} {
		request(host, metadata, "", "", 404)
		request(host, "/oauth/register", "{}", "", 404)
	}
	{
		const base = alt
		if parse(request(base, metadata, "", "", 200)).Str("issuer") != base {
			t.Fatal("issuer")
		}
		if parse(request(base, "/.well-known/oauth-protected-resource/mcp", "", "", 200)).Str("resource") != base+"/mcp" {
			t.Fatal("resource")
		}
	}
	if !strings.Contains(request(alt, "/mcp", "{}", "", 401).Header().Get("WWW-Authenticate"), alt+"/.well-known/oauth-protected-resource/mcp") {
		t.Fatal("challenge")
	}
	id := parse(request(alt, "/oauth/register", pack(obj{"redirect_uris": []string{chatRedirect}, "token_endpoint_auth_method": "none"}), "", 201)).Str("client_id")
	v := token()
	sum := sha256.Sum256([]byte(v))
	q := url.Values{"response_type": {"code"}, "client_id": {id}, "state": {"test"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "redirect_uri": {chatRedirect}, "resource": {main + "/mcp"}}
	request(main, "/oauth/authorize?"+q.Encode(), "", "", 404)
	request(alt, "/oauth/authorize?"+q.Encode(), "", "", 400)
	q.Set("resource", alt+"/mcp")
	path := "/oauth/authorize?" + q.Encode()
	cookie = request(alt, path, "", "", 200).Result().Cookies()[0]
	form := url.Values{"alias": {"Friday"}, "key": {key}, "decision": {"approve"}, "csrf": {digest(cookie.Value + q.Encode())}}
	redirect, err := url.Parse(request(alt, path, form.Encode(), "", 303).Header().Get("Location"))
	must(err)
	if redirect.Query().Get("iss") != alt {
		t.Fatal("issuer mismatch")
	}
	p := url.Values{"client_id": {id}, "redirect_uri": {chatRedirect}, "grant_type": {"authorization_code"}, "code": {redirect.Query().Get("code")}, "resource": {alt + "/mcp"}, "code_verifier": {v}}
	request(main, "/oauth/token", p.Encode(), "", 404)
	access := parse(request(alt, "/oauth/token", p.Encode(), "", 200)).Str("access_token")
	rpc := pack(obj{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": obj{"name": "get_me"}})
	request(main, "/mcp", rpc, access, 404)
	if !strings.Contains(request(alt, "/mcp", rpc, access, 200).Body.String(), "Friday") {
		t.Fatal("identity")
	}
	f.call("admin", "listen", obj{"proxy": "1", "public_url": main, "addr": "127.0.0.1:0"}, 200)
	request(alt, "/mcp", rpc, access, 200)
}

func TestIssuerMigration(t *testing.T) {
	f := setup(t)
	db := f.s.DB
	exec := func(q string, args ...any) { _, e := db.Exec(q, args...); must(e) }
	for _, table := range []string{"mcp_config", "oauth_clients"} {
		exec("alter table " + table + " add column secondary text not null default ''")
	}
	const base = "https://mcp.example.com"
	const old = "https://example.com/agent-room"
	exec("update mcp_config set base=?,secondary=?", old, base)
	exec("insert into oauth_clients(id,secondary) values('legacy',''),('dedicated',?)", base)
	for client, resource := range map[string]string{"legacy": old + "/mcp", "dedicated": base + "/mcp", "room-tunnel": "local"} {
		exec("insert into oauth_grants(uid,client,resource) values(1,?,?)", client, resource)
		exec("insert into mcp_subs(id,gid) select client,id from oauth_grants where client=?", client)
		exec("insert into mcp_outbox(sub,event) values(?,?)", client, client)
	}
	migrateMCPIssuer(db)
	migrateMCPIssuer(db)
	var got string
	must(db.QueryRow("select base from mcp_config").Scan(&got))
	if got != base {
		t.Fatal(got)
	}
	must(db.QueryRow("select group_concat(event) from (select event from mcp_outbox join mcp_subs on sub=mcp_subs.id join oauth_grants on gid=oauth_grants.id order by event)").Scan(&got))
	if got != "dedicated,room-tunnel" {
		t.Fatal(got)
	}
}
