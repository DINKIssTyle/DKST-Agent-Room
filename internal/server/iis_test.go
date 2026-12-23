package server

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIISConfig(t *testing.T) {
	f := setup(t)
	in := obj{"addr": "127.0.0.1:8787", "public_url": "https://chat.example.com/team/agent-room/"}
	preview := func() string {
		t.Helper()
		var result obj
		must(json.Unmarshal([]byte(f.call("admin", "iis-config", in, 200)), &result))
		body := result.Str("xml")
		var doc struct {
			Rules []struct {
				Name string `xml:"name,attr"`
			} `xml:"system.webServer>rewrite>rules>rule"`
		}
		if err := xml.Unmarshal([]byte(body), &doc); err != nil || len(doc.Rules) == 0 || !strings.Contains(body, result.Str("rules")) {
			t.Fatal(err, body)
		}
		return body
	}
	body := preview()
	for _, want := range []string{`^chat\.example\.com(:443)?$`, "^team/agent-room$", `url="/team/agent-room/"`, "^team/agent-room/(.*)$", "http://127.0.0.1:8787/{R:1}", `appendQueryString="true"`, `input="{HTTPS}"`} {
		if !strings.Contains(body, want) {
			t.Fatal(want, body)
		}
	}
	in["addr"], in["proxy_ip"], in["public_url"] = "0.0.0.0:9080", "192.168.0.4", "https://chat.example.com:8443"
	f.call("admin", "iis-config", in, 400)
	in["upstream_ip"] = "192.168.0.5"
	body = preview()
	if strings.Contains(body, "Redirect") || !strings.Contains(body, "^(.*)$") || !strings.Contains(body, ":8443$") || !strings.Contains(body, "http://192.168.0.5:9080/{R:1}") {
		t.Fatal(body)
	}
	for _, addr := range []string{"127.0.0.1:0", "192.168.0.4:8787", "example.org:8787", "192.168.0.5:65536"} {
		in["addr"] = addr
		f.call("admin", "iis-config", in, 400)
	}
	in["addr"] = "192.168.0.5:9080"
	if preview() != body {
		t.Fatal("unexpected LAN target")
	}
	in["public_url"] = "https://chat.example.com/api/v1"
	f.call("admin", "iis-config", in, 400)
}

func TestIISPreservesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.config")
	must(writeNewConfig(path, "original"))
	if !os.IsExist(writeNewConfig(path, "replacement")) {
		t.Fatal("expected conflict")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "original" {
		t.Fatal(string(got), err)
	}
}
