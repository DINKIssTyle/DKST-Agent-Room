package server

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMCPTraceSafe(t *testing.T) {
	f := setup(t)
	s := f.s
	s.MCP.SetRecentMCP([]obj{{"at_ms": time.Now().Add(-time.Minute).UnixMilli(), "method": "OLD", "status": 200}})
	for i := 0; i < 15; i++ {
		r := httptest.NewRequest("POST", "/oauth/register?code=secret_marker", strings.NewReader(`{"client_name":"secret_marker","redirect_uris":["https://example.com/secret_marker"]}`))
		r.Header.Set("Cookie", "key=secret_marker")
		r.Header.Set("Authorization", "Bearer secret_marker")
		s.Public().ServeHTTP(httptest.NewRecorder(), r)
	}
	report := s.mcpTrace().Str("text")
	if strings.Contains(report, "secret_marker") || strings.Contains(report, "OLD") || strings.Count(report, "POST /oauth/register ") != 15 {
		t.Fatal(report)
	}
}
