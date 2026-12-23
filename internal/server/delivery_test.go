package server

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDeliveryReport(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	f.user("프라이데이", "mcp", "")
	send := func() { f.call(h, "messages", obj{"room": 1, "text": "@프라이데이 비공개본문"}, 200) }
	check := func(id int, wants ...string) {
		t.Helper()
		report := f.call("admin", "mcp-delivery", obj{"id": id}, 200)
		for _, want := range wants {
			if !strings.Contains(report, want) {
				t.Fatalf("missing %q: %s", want, report)
			}
		}
		if strings.Contains(report, "비공개본문") || strings.Contains(report, "example.org") {
			t.Fatal(report)
		}
	}
	send()
	check(1, "활성 구독 0건")
	f.s.Transaction(func(q tx) any {
		q.Run("insert into oauth_grants(uid,until_at) values(2,unixepoch()+600)")
		q.Run("insert into mcp_subs(id,gid,room,callback,secret,expires) values('test',1,0,'https://example.org',?,unixepoch()+600)", f.s.keyCipher(true).Seal(nil, nil, []byte(token()), []byte("mcp:test")))
		return nil
	})
	send()
	check(2, "활성 구독 1건", "대기 중")
	status := 410
	f.s.MCP.EventClient.Transport = callbackTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if !f.s.MCP.SendEvent() {
		t.Fatal("not sent")
	}
	check(2, "최초 발송 시도", "HTTP 410", "구독 삭제", "현재 활성 구독 없음")
	_, err := f.s.DB.Exec("drop table mcp_delivery_log")
	must(err)
	check(2, "요청별 이력 없음")
}
