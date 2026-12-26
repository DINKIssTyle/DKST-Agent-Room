package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"dkst/room/internal/store"
)

func TestAgentServerLogsAccessAndFiltering(t *testing.T) {
	f := setup(t)
	humanKey := f.user("사용자", "human", "")
	restKey := f.user("진단봇", "rest", "")
	mcpKey := f.user("엠시피봇", "mcp", "")

	// Find user IDs from admin state.
	var st struct {
		Users []obj `json:"users"`
	}
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &st))
	uidByName := map[string]int{}
	for _, u := range st.Users {
		uidByName[u.Str("name")] = u.Num("id")
	}
	humanID := uidByName["사용자"]
	restID := uidByName["진단봇"]
	mcpID := uidByName["엠시피봇"]

	// Denied by default for both agents and humans.
	f.call(restKey, "server-logs", nil, 403)
	f.call(humanKey, "server-logs", nil, 403)

	// Attempting to grant log_access to a human user must remain disabled.
	f.call("admin", "user", obj{"id": humanID, "name": "사용자", "kind": "human", "log_access": true}, 200)
	f.call(humanKey, "server-logs", nil, 403)

	// Record sample server logs, an MCP request (and empty-body OAuth probe), and failed jobs.
	f.s.RecordServerLog("server", "error", "첫번째 오류", "detail-1")
	f.s.RecordServerLog("speech", "warn", "음성 경고", "detail-2")
	f.s.RecordServerLog("server", "error", "최근 오류", "detail-3")
	f.call("admin", "listen", obj{"proxy": "1", "public_url": "https://example.com/agent-room", "addr": "127.0.0.1:0"}, 200)
	f.call("admin", "mcp-settings", obj{"enabled": true, "base": "https://mcp.example.com"}, 200)
	probeReq := httptest.NewRequest("POST", "/mcp", strings.NewReader(""))
	probeReq.Host = "mcp.example.com"
	f.s.Public().ServeHTTP(httptest.NewRecorder(), probeReq)

	// Job 1: polled and fetched, then failed without reply -> diagnosis_hint = fetched_no_reply.
	f.call(humanKey, "messages", obj{"room": 1, "text": "@진단봇 상태 점검"}, 200)
	f.call(restKey, "events", nil, 200)
	var jobID int
	f.s.Transaction(func(tr tx) any {
		j := tr.One("select id from jobs where uid=? order by id desc limit 1", restID)
		jobID = j.Num("id")
		tr.Run("update jobs set state='failed',error='연결 시간 초과',failed_at=unixepoch() where id=?", jobID)
		return nil
	})
	// Job 2: never fetched -> diagnosis_hint = not_fetched.
	f.call(humanKey, "messages", obj{"room": 1, "text": "@진단봇 미수신 테스트"}, 200)
	f.s.Transaction(func(tr tx) any {
		j := tr.One("select id from jobs where uid=? order by id desc limit 1", restID)
		tr.Run("update jobs set state='failed',error='5분간 응답 없음',failed_at=unixepoch() where id=?", j.Num("id"))
		return nil
	})

	// Grant log_access to REST agent.
	f.call("admin", "user", obj{"id": restID, "name": "진단봇", "kind": "rest", "log_access": true}, 200)

	// /me reflects log_access=1.
	var me obj
	must(json.Unmarshal([]byte(f.call(restKey, "me", nil, 200)), &me))
	if !me.Flag("log_access") {
		t.Fatalf("expected log_access=1 in /me, got %v", me)
	}

	// Full logs query returns all diagnostic sections without leaking secrets.
	raw := f.call(restKey, "server-logs", nil, 200)
	for _, secret := range []string{restKey, humanKey, mcpKey, f.s.Dir} {
		if strings.Contains(raw, secret) {
			t.Fatalf("sensitive value leaked in server-logs response: %q", secret)
		}
	}
	var full struct {
		Status struct {
			Running bool           `json:"running"`
			Speech  map[string]any `json:"speech"`
		} `json:"status"`
		ServerLogs       []obj `json:"server_logs"`
		FailedJobs       []obj `json:"failed_jobs"`
		MCPRecent        []obj `json:"mcp_recent"`
		MCPRegistrations []obj `json:"mcp_registrations"`
		MCPTrace         obj   `json:"mcp_trace"`
		Tunnel           obj   `json:"tunnel"`
		PushErrors       []obj `json:"push_errors"`
	}
	must(json.Unmarshal([]byte(raw), &full))
	if len(full.ServerLogs) != 3 || full.ServerLogs[0].Str("summary") != "최근 오류" || full.ServerLogs[0].Str("at_utc") == "" {
		t.Fatalf("unexpected server_logs: %v", full.ServerLogs)
	}
	if len(full.FailedJobs) != 2 {
		t.Fatalf("expected 2 failed_jobs, got %v", full.FailedJobs)
	}
	// Newest failed job was never fetched.
	unfetched := full.FailedJobs[0]
	if unfetched.Str("kind") != "rest" || unfetched.Str("diagnosis_hint") != "not_fetched" || unfetched["fetched_at"] != nil || unfetched.Str("created_at") == "" || unfetched.Str("failed_at") == "" || unfetched.Str("agent_last_polled_at") == "" {
		t.Fatalf("unexpected unfetched failed_job: %v", unfetched)
	}
	// Earlier failed job was fetched via GET /events before failing.
	fetched := full.FailedJobs[1]
	if fetched.Str("error") != "연결 시간 초과" || fetched.Str("diagnosis_hint") != "fetched_no_reply" || fetched.Str("fetched_at") == "" || fetched.Str("failed_at") == "" {
		t.Fatalf("unexpected fetched failed_job: %v", fetched)
	}
	if len(full.MCPRecent) != 1 {
		t.Fatalf("expected 1 mcp_recent entry, got %d", len(full.MCPRecent))
	}
	rec := full.MCPRecent[0]
	if _, hasAmbiguous := rec["ms"]; hasAmbiguous {
		t.Fatalf("expected ambiguous ms field to be removed, got %v", rec)
	}
	if rec["at_ms"] == nil || rec.Str("at_utc") == "" || rec["duration_ms"] == nil || rec.Num("duration_ms") < 0 || rec.Num("duration_ms") > 60000 || !rec.Flag("oauth_probe") {
		t.Fatalf("expected explicit at_ms, at_utc, duration_ms, and oauth_probe fields, got %v", rec)
	}
	if full.MCPTrace.Str("text") == "" {
		t.Fatalf("expected mcp_trace text")
	}

	// Section filtering and limit.
	var limited obj
	must(json.Unmarshal([]byte(f.call(restKey, "server-logs?section=server&limit=2", nil, 200)), &limited))
	logs := limited["server_logs"].([]any)
	if len(logs) != 2 {
		t.Fatalf("expected 2 server_logs with limit=2, got %d", len(logs))
	}
	if _, hasJobs := limited["failed_jobs"]; hasJobs {
		t.Fatalf("expected failed_jobs to be omitted when section=server")
	}

	// Delivery report query.
	var delivery obj
	must(json.Unmarshal([]byte(f.call(restKey, fmt.Sprintf("server-logs?section=delivery&job=%d", jobID), nil, 200)), &delivery))
	delObj := asObj(delivery["delivery"])
	if delObj.Num("job") != jobID || !strings.Contains(delObj.Str("text"), fmt.Sprintf("#%d", jobID)) {
		t.Fatalf("unexpected delivery report: %v", delObj)
	}

	// Invalid section and missing job for delivery return 400.
	f.call(restKey, "server-logs?section=unknown", nil, 400)
	f.call(restKey, "server-logs?section=delivery", nil, 400)

	// MCP tool get_server_logs checks permission and works when granted.
	callMCP := func(args obj) (res obj, failCode int) {
		defer func() {
			if v := recover(); v != nil {
				if fl, ok := v.(store.Failure); ok {
					failCode = fl.Code
					return
				}
				panic(v)
			}
		}()
		f.s.Transaction(func(tr tx) any {
			u := tr.One("select id,name,kind,voice,leader,log_access from users where id=?", mcpID)
			res = f.s.callTool(tr, u, obj{"name": "get_server_logs", "arguments": map[string]any(args)})
			return nil
		})
		return res, 0
	}
	if _, code := callMCP(obj{"section": "server"}); code != 403 {
		t.Fatalf("expected 403 for MCP agent without log_access, got %d", code)
	}

	f.call("admin", "user", obj{"id": mcpID, "name": "엠시피봇", "kind": "mcp", "log_access": true}, 200)
	res, code := callMCP(obj{"section": "server", "limit": float64(1)})
	if code != 0 {
		t.Fatalf("expected MCP get_server_logs to succeed, got failure %d", code)
	}
	content := res["content"].([]obj)
	if len(content) == 0 || !strings.Contains(content[0].Str("text"), "최근 오류") {
		t.Fatalf("unexpected MCP get_server_logs response: %v", res)
	}
	resDel, code := callMCP(obj{"section": "delivery", "job_id": float64(jobID)})
	if code != 0 || !strings.Contains(resDel["content"].([]obj)[0].Str("text"), fmt.Sprintf("#%d", jobID)) {
		t.Fatalf("unexpected MCP delivery response: code=%d res=%v", code, resDel)
	}

	// Revoking log_access immediately blocks access again.
	f.call("admin", "user", obj{"id": restID, "name": "진단봇", "kind": "rest", "log_access": false}, 200)
	f.call(restKey, "server-logs", nil, 403)
}

func TestServerLogsAuditAndRedaction(t *testing.T) {
	f := setup(t)
	humanKey := f.user("사용자", "human", "")
	restKey := f.user("튜즈데이", "rest", "")

	var st struct {
		Users []obj `json:"users"`
	}
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &st))
	var restID int
	for _, u := range st.Users {
		if u.Str("name") == "튜즈데이" {
			restID = u.Num("id")
		}
	}
	f.call("admin", "user", obj{"id": restID, "name": "튜즈데이", "kind": "rest", "log_access": true}, 200)

	// Record a server log containing simulated secrets and PII.
	f.s.RecordServerLog("server", "error", "auth failed for alice@example.com", "Authorization: Bearer super_secret_token_12345 room_0123456789abcdef0123456789abcdef sk-1234567890abcdef123456 password=my_pass_99 phone=010-1234-5678")

	// Simulate regular 60s polling cadence and a fetched-then-failed job.
	baseMS := int64(1700000000000)
	for i := 0; i < 6; i++ {
		f.s.Room.Polling.Observe(restID, baseMS+int64(i)*60000)
	}
	f.call(humanKey, "messages", obj{"room": 1, "text": "@튜즈데이 확인"}, 200)
	var jobID int
	f.s.Transaction(func(tr tx) any {
		j := tr.One("select id from jobs where uid=? order by id desc limit 1", restID)
		jobID = j.Num("id")
		tr.Run("update jobs set fetched_at=created+120,state='failed',error='token=leak_me_12345 10분간 응답 없음',failed_at=created+600 where id=?", jobID)
		return nil
	})

	raw := f.call(restKey, fmt.Sprintf("server-logs?section=all&limit=10&job=%d", jobID), nil, 200)
	for _, leaked := range []string{
		"alice@example.com",
		"super_secret_token_12345",
		"0123456789abcdef0123456789abcdef",
		"sk-1234567890abcdef123456",
		"my_pass_99",
		"010-1234-5678",
		"leak_me_12345",
	} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("expected %q to be redacted in server-logs response: %s", leaked, raw)
		}
	}
	var resp struct {
		FailedJobs []obj `json:"failed_jobs"`
	}
	must(json.Unmarshal([]byte(raw), &resp))
	if len(resp.FailedJobs) != 1 {
		t.Fatalf("expected 1 failed_job, got %v", resp.FailedJobs)
	}
	fj := resp.FailedJobs[0]
	if fj.Num("fetch_delay_sec") != 120 || fj.Num("agent_poll_interval_sec") != 60 {
		t.Fatalf("expected fetch_delay_sec=120 and agent_poll_interval_sec=60, got %v", fj)
	}

	// Verify audit entry is visible in admin state.
	var adminState struct {
		LogAudit []obj `json:"logAudit"`
	}
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &adminState))
	if len(adminState.LogAudit) != 1 {
		t.Fatalf("expected 1 logAudit entry, got %v", adminState.LogAudit)
	}
	a := adminState.LogAudit[0]
	if a.Num("uid") != restID || a.Str("name") != "튜즈데이" || a.Str("kind") != "rest" || a.Str("section") != "all" || a.Num("lim") != 10 || a.Num("job") != jobID {
		t.Fatalf("unexpected audit entry: %v", a)
	}
}
