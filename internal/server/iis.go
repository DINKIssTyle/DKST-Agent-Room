package server

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"

	"dkst/room/internal/store"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func iisConfig(in store.Obj) store.Obj {
	u := publicURL(in.Str("public_url"))
	host, port, err := net.SplitHostPort(strings.TrimSpace(in.Str("addr")))
	ip := net.ParseIP(host)
	n, portErr := strconv.ParseUint(port, 10, 16)
	store.Require(err == nil && ip != nil && portErr == nil && n > 0, 400, "수신 IP와 고정 포트(1~65535)를 확인하세요.")
	source := strings.TrimSpace(in.Str("proxy_ip"))
	if _, err := proxyHandler(host, source, nil); err != nil {
		panic(store.Failure{Code: 400, Msg: err.Error()})
	}
	if ip.IsUnspecified() {
		ip = net.ParseIP(strings.TrimSpace(in.Str("upstream_ip")))
		store.Require(ip.IsPrivate(), 400, "IIS에서 연결할 Agent Room 컴퓨터의 내부 IP를 입력하세요.")
	}
	store.Require(!ip.Equal(net.ParseIP(source)), 400, "Agent Room 내부 IP와 IIS 프록시 IP를 구분해 입력하세요.")
	target := "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(int(n)))
	// PublicBase limits host and path to XML-safe characters. Match only this binding.
	binding := regexp.QuoteMeta(u.Hostname())
	if u.Port() == "" || u.Port() == "443" {
		binding += "(:443)?"
	} else {
		binding += ":" + u.Port()
	}
	conditions := fmt.Sprintf(`          <conditions>
            <add input="{HTTPS}" pattern="^on$" />
            <add input="{HTTP_HOST}" pattern="^%s$" />
          </conditions>`, binding)
	path := strings.Trim(u.Path, "/")
	prefix, rules := "", ""
	if path != "" {
		prefix = path + "/"
		rules = fmt.Sprintf(`        <rule name="DKST Agent Room directory" stopProcessing="true">
          <match url="^%s$" />
%s
          <action type="Redirect" url="/%s" redirectType="Found" appendQueryString="true" />
        </rule>
`, regexp.QuoteMeta(path), conditions, prefix)
	}
	rules += fmt.Sprintf(`        <rule name="DKST Agent Room proxy" stopProcessing="true">
          <match url="^%s(.*)$" />
%s
          <action type="Rewrite" url="%s/{R:1}" appendQueryString="true" />
        </rule>`, regexp.QuoteMeta(prefix), conditions, target)
	xml := `<?xml version="1.0" encoding="utf-8"?>
<configuration>
  <system.webServer>
    <rewrite>
      <rules>
` + rules + `
      </rules>
    </rewrite>
  </system.webServer>
</configuration>
`
	return store.Obj{"xml": xml, "rules": rules, "target": target, "root": path == ""}
}

func saveIISConfig(xml string) store.Obj {
	path, err := application.Get().Dialog.SaveFile().SetFilename("web.config").AddFilter("IIS web.config", "*.config").PromptForSingleSelection()
	store.Must(err)
	if path != "" {
		err = writeNewConfig(path, xml)
		store.Require(!os.IsExist(err), 400, "기존 파일은 덮어쓸 수 없습니다. 다른 폴더를 선택하거나 규칙만 복사하세요.")
		store.Must(err)
	}
	return store.Obj{"path": path}
}

func writeNewConfig(path, xml string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(xml)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}
