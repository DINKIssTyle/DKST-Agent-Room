function iisWizard() {
  return `<details id="iisWizard">
    <summary>IIS URL 재작성 · web.config 생성 마법사</summary>
    <div class="stack" style="margin-top:12px">
      <small>1. IIS 사이트의 HTTPS 바인딩과 URL Rewrite 설치를 확인하고 ARR에서 Enable proxy를 켜세요. 위 입력값으로 미리 보며 서버 설정은 변경되지 않습니다.</small>
      <label id="iisAddress" hidden>Agent Room 컴퓨터의 내부 IP
        <input id="iisIP" placeholder="예시 192.168.0.5">
        <small>모든 주소에서 수신할 때 IIS가 접속할 실제 IP를 입력하세요.</small>
      </label>
      <button type="button" class="outline" id="iisPreview">2. 재작성 규칙 미리 보기</button>
      <div id="iisResult" class="stack" hidden>
        <strong id="iisTarget" class="status-addr"></strong>
        <div class="hint" id="iisRoot" hidden>이 도메인의 모든 HTTPS 요청이 Agent Room으로 전달됩니다. 기존 홈페이지를 유지하려면 공개 URL에 /agent-room 같은 경로를 추가하세요.</div>
        <label>web.config<textarea readonly id="iisXML" rows="9" wrap="off" style="font:12px/1.5 monospace"></textarea></label>
        <small>3. 새 사이트는 사이트 루트에 파일을 저장하세요. 기존 web.config가 있으면 백업 후 rewrite → rules 안에서 전체 경로를 처리하는 규칙 앞에 추가하세요. 같은 이름의 규칙은 교체하세요.</small>
        <div class="row">
          <button type="button" class="outline" id="iisCopy">규칙만 복사</button>
          <button type="button" class="outline" id="iisSave">web.config 저장</button>
        </div>
        <small>서버 설정을 적용한 뒤 아래 주소에서 키 없이 401 JSON 응답이 오는지 확인하세요.</small>
        <small class="status-addr" id="iisCheck"></small>
      </div>
    </div>
  </details>`;
}

function bindIIS(form) {
  const {addr, public_url, proxy_ip} = form.elements;
  const result = $("iisResult");
  let revision = 0;
  function reset() {
    revision++;
    result.hidden = true;
    $("iisAddress").hidden = !/^(0\.0\.0\.0|\[::\]):/.test(addr.value.trim());
  }
  form.addEventListener("input", reset);
  reset();
  $("iisPreview").onclick = async () => {
    if (!form.reportValidity()) return;
    const current = revision;
    const data = {addr: addr.value, public_url: public_url.value,
      proxy_ip: proxy_ip.disabled ? "" : proxy_ip.value, upstream_ip: $("iisIP").value};
    const preview = $("iisPreview");
    preview.disabled = true;
    try {
      const config = await call("iis-config", data);
      if (!form.isConnected || current !== revision) return;
      const base = data.public_url.trim().replace(/\/$/, "");
      $("iisTarget").textContent = base + "/ → " + config.target + "/";
      $("iisRoot").hidden = !config.root;
      $("iisCheck").textContent = base + "/api/v1/me";
      const xml = $("iisXML");
      xml.value = config.xml;
      $("iisCopy").onclick = async () => {
        const start = xml.value.indexOf(config.rules);
        xml.focus();
        xml.setSelectionRange(start, start + config.rules.length);
        try {
          await navigator.clipboard.writeText(config.rules);
        } catch {
          if (!document.execCommand("copy")) return notify("선택한 규칙을 직접 복사하세요.");
        }
        notify("규칙을 복사했습니다.");
      };
      $("iisSave").onclick = async () => {
        const {path} = await call("iis-config", {...data, save: "1"});
        if (path) notify("저장했습니다. " + path);
      };
      result.hidden = false;
      result.scrollIntoView({block: "nearest"});
    } finally {
      preview.disabled = false;
    }
  };
}
