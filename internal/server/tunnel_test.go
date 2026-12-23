package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dkst/room/internal/mcp"
)

func TestTunnelIsolation(t *testing.T) {
	f := setup(t)
	defer f.s.MCP.StopTunnel()
	f.user("Dot", "mcp", "")
	f.user("Owner", "human", "")
	path, e := os.Executable()
	must(e)
	cfg := obj{"uid": 2, "executable": path, "tunnel": "tunnel_example", "runtime": "demo-runtime-token"}
	f.call("admin", "tunnel-start", cfg, 400)
	cfg["uid"] = 1
	f.s.Transaction(func(tx tx) any {
		f.s.configureTunnel(tx, cfg)
		tx.Run("update oauth_grants set access=? where client='room-tunnel'", digest("test"))
		tx.Run("update mcp_config set base='https://chat.example.com'")
		tx.Run("insert into oauth_grants(uid,client,resource,access,expires,until_at) values(1,'web','https://chat.example.com/mcp',?,unixepoch()+300,unixepoch()+600)", digest("web"))
		return nil
	})
	rpc := func(h http.Handler, key, method string, code int) string {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(pack(obj{"id": 1, "jsonrpc": "2.0", "method": method, "params": obj{"name": "get_me"}})))
		r.Host = "chat.example.com"
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s got %d", method, w.Code)
		}
		return w.Body.String()
	}
	local := f.s.MCP.TunnelHandler()
	rpc(local, "", "initialize", 401)
	rpc(local, "web", "tools/call", 401)
	rpc(f.s.Public(), "test", "tools/call", 401)
	if strings.Contains(rpc(local, "test", "tools/list", 200), "oauth2") || !strings.Contains(rpc(local, "test", "tools/call", 200), "Dot") {
		t.Fatal("local tools")
	}
	if !strings.Contains(rpc(local, "test", "events/list", 200), requested) {
		t.Fatal("events")
	}
	if strings.Contains(f.call("admin", "state", obj{}, 200), "demo-runtime-token") {
		t.Fatal("key in admin state")
	}
	f.call("admin", "tunnel-stop", obj{}, 200)
	rpc(local, "test", "tools/call", 401)
	rpc(f.s.Public(), "web", "tools/call", 200)
	f.s.Transaction(func(tx tx) any {
		f.s.configureTunnel(tx, cfg)
		mcp.ConfigureMCP(tx, obj{})
		return nil
	})
	var state obj
	must(json.Unmarshal([]byte(f.call("admin", "tunnel-status", obj{}, 200)), &state))
	if !f.s.tunnelActive(state.Num("gid")) {
		t.Fatal("OAuth disable stopped tunnel")
	}
	f.call("admin", "revoke", obj{"id": 1}, 200)
	if f.s.tunnelActive(state.Num("gid")) {
		t.Fatal("revoked agent retained access")
	}
}

func TestTunnelProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test client")
	}
	f := setup(t)
	defer f.s.MCP.StopTunnel()
	f.user("Dot", "mcp", "")
	path := filepath.Join(f.s.Dir, "mock tunnel-client")
	must(os.WriteFile(path, []byte(`#!/usr/bin/env python3
import http.server,json,os,sys,urllib.request
assert sys.argv[1:3]==["run","--config"]
raw=open(sys.argv[3]).read()
assert 'demo-runtime-token' not in raw and os.environ['DKST_ROOM_RUNTIME']=='demo-runtime-token'
config=json.loads(raw)
url=config['mcp']['server_urls'][0]['url']
assert url.startswith("http://127.0.0.1:")
req=urllib.request.Request(url,data=b'{"id":1,"jsonrpc":"2.0","method":"tools/call","params":{"name":"get_me"}}',headers={'Authorization':os.environ['DKST_ROOM_LOCAL']})
assert b'Dot' in urllib.request.urlopen(req).read()
class Handler(http.server.BaseHTTPRequestHandler):
 def do_GET(self):
  self.send_response(200 if self.path=='/readyz' else 404)
  self.end_headers()
host,port=config['health']['listen_addr'].split(':')
http.server.HTTPServer((host,int(port)),Handler).serve_forever()
`), 0700))
	cfg := obj{"uid": 1, "executable": path, "tunnel": "tunnel_example", "runtime": "demo-runtime-token"}
	f.call("admin", "tunnel-start", cfg, 200)
	wait := func() {
		for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); {
			if f.s.MCP.TunnelStatusText() == "클라이언트 준비됨" {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal(f.s.MCP.TunnelStatusText())
	}
	wait()
	f.s.MCP.StopTunnel()
	f.s.MCP.ResumeTunnel()
	wait()
	f.call("admin", "tunnel-stop", obj{}, 200)
	cfg["runtime"] = ""
	cfg["tunnel"] = "tunnel_changed"
	f.call("admin", "tunnel-start", cfg, 400)
	f.call("admin", "tunnel-clear", obj{}, 200)
	if strings.Contains(f.call("admin", "tunnel-status", obj{}, 200), "tunnel_example") {
		t.Fatal("configuration retained")
	}
}

func TestTunnelPolling(t *testing.T) {
	for body, want := range map[string]string{
		`{"component":"control-plane","status":"degraded","state":"backoff","details":{"http_status":429,"consecutive_failures":2,"next_retry":"2026-12-22T14:29:13Z"}}`: "429",
		`{"component":"control-plane","status":"ok","state":"polling","details":{"last_success":"2026-12-22T14:29:19Z"}}`:                                                "폴링 정상",
		`{"component":"control-plane","status":"degraded","details":{"http_status":403}}`:                                                                                "권한 확인",
		`{}`: "확인 불가",
	} {
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/health/control-plane" {
				t.Error(r.URL.Path)
			}
			w.Write([]byte(body))
		}))
		got := tunnelPolling(context.Background(), h.Client(), strings.TrimPrefix(h.URL, "http://"))
		h.Close()
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
}
