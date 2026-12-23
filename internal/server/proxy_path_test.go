package server

import (
	"crypto/tls"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// Model two separate TLS sessions and the IIS-to-host HTTP hop. All sockets
// are loopback. This tests failure signatures, not the actual Muse TLS policy.
func TestMuseProxyPath(t *testing.T) {
	const initRPC = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`
	const registration = `{"redirect_uris":["https://agent.meta.ai/api/hatch/oauth/callback"],"token_endpoint_auth_method":"none"}`
	for _, tc := range []struct {
		name, fault, path, body string
		status, iis, host, mcp  int
	}{
		{"initialize", "", "mcp", initRPC, 200, 1, 1, 1},
		{"rest", "", "api/v1/me", "", 401, 1, 1, 0},
		{"guide", "", "AGENT.md", "", 200, 1, 1, 0},
		{"registration", "", "oauth/register", registration, 201, 1, 1, 1},
		{"callback_rejected", "", "oauth/register", strings.Replace(registration, "callback", "wrong", 1), 400, 1, 1, 1},
		{"untrusted_VM", "peer", "mcp", initRPC, 403, 1, 1, 0},
		{"host_offline", "offline", "mcp", initRPC, 502, 1, 0, 0},
		{"egress_stops", "stop", "mcp", initRPC, 0, 0, 0, 0},
		{"TLS_mismatch", "tls", "mcp", initRPC, 0, 0, 0, 0},
		{"TLS_mismatch_REST", "tls", "api/v1/me", "", 0, 0, 0, 0},
		{"TLS_mismatch_guide", "tls", "AGENT.md", "", 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.s.Transaction(func(tx tx) any {
				tx.Run("update mcp_config set base='https://mcp.example.com'")
				return nil
			})
			var iisHits, hostHits atomic.Int32
			handler, err := proxyHandler("0.0.0.0", "192.168.0.4", f.s.Public())
			must(err)
			host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hostHits.Add(1)
				r.RemoteAddr = "192.168.0.4:45000"
				if tc.fault == "peer" {
					r.RemoteAddr = "192.168.0.5:45000"
				}
				handler.ServeHTTP(w, r)
			}))
			defer host.Close()
			if tc.fault == "offline" {
				host.Close()
			}
			target, err := url.Parse(host.URL)
			must(err)
			arr := httputil.NewSingleHostReverseProxy(target)
			arr.Transport = &http.Transport{DisableKeepAlives: true}
			arr.ErrorLog = log.New(io.Discard, "", 0)
			rewrite := http.StripPrefix("/agent-room", arr)
			vm := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				iisHits.Add(1)
				if r.Host == "mcp.example.com" {
					arr.ServeHTTP(w, r)
					return
				}
				rewrite.ServeHTTP(w, r)
			}))
			vm.Config.ErrorLog = log.New(io.Discard, "", 0)
			vm.TLS = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12}
			vm.StartTLS()
			defer vm.Close()
			upstream := vm.Client()
			if tc.fault == "tls" {
				upstream.Transport.(*http.Transport).TLSClientConfig.MinVersion = tls.VersionTLS13
			}
			// Simulate a relay that closes the downstream session without HTTP on failure.
			dedicated := tc.path == "mcp" || tc.path == "oauth/register"
			relay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.fault == "stop" {
					panic(http.ErrAbortHandler)
				}
				req, e := http.NewRequest(r.Method, vm.URL+r.URL.RequestURI(), r.Body)
				must(e)
				req.Header = r.Header.Clone()
				if dedicated {
					req.Host = "mcp.example.com"
				}
				res, e := upstream.Do(req)
				if e != nil {
					if tc.fault != "tls" || !strings.Contains(e.Error(), "protocol version") {
						t.Errorf("unexpected upstream error: %v", e)
					}
					panic(http.ErrAbortHandler)
				}
				defer res.Body.Close()
				w.WriteHeader(res.StatusCode)
				io.Copy(w, res.Body)
			}))
			defer relay.Close()
			method := "POST"
			if tc.body == "" {
				method = "GET"
			}
			requestPath := "/agent-room/" + tc.path
			if dedicated {
				requestPath = "/" + tc.path
			}
			req, e := http.NewRequest(method, relay.URL+requestPath, strings.NewReader(tc.body))
			must(e)
			req.Header.Set("Content-Type", "application/json")
			res, e := relay.Client().Do(req)
			status := 0
			if e == nil {
				status = res.StatusCode
				res.Body.Close()
			} else if !strings.HasSuffix(e.Error(), "EOF") {
				t.Fatal(e)
			}
			logs := f.s.MCP.RecentMCPCount()
			t.Logf("HTTP=%d (0=EOF) IIS=%d host=%d MCP=%d", status, iisHits.Load(), hostHits.Load(), logs)
			if status != tc.status || int(iisHits.Load()) != tc.iis || int(hostHits.Load()) != tc.host || logs != tc.mcp {
				t.Fatal("unexpected path")
			}
		})
	}
}
