const appNames = { dot: "Dot", tunnel: "Dot", muse: "Muse", pickle: "피클", gemini: "제미나이" };
const methodName = (app) => ({ tunnel: "전용 터널", pickle: "API", gemini: "커스텀 MCP" })[app] || "MCP";

function chooseApp() {
  const choices = [
    ["human", "사용자", "채팅방에 직접 참여"],
    ["dot", "Dot", "공개 MCP 또는 전용 터널"],
    ["muse", "Muse", "MCP 커넥터"],
    ["pickle", "피클", "API 키로 연결"],
    ["gemini", "제미나이", "커스텀 MCP"],
    ["other", "기타", "연결 방식 직접 선택"],
  ];
  modal(
    "누구를 추가할까요?",
    '<div class="app-grid">' +
      choices
        .map(
          ([app, title, hint]) =>
            `<button class="app-choice" data-app="${app}" onclick="${app === "dot" ? "chooseDot()" : "edit(0,'" + app + "')"}">
        <strong>${title}</strong><small>${hint}</small></button>`,
        )
        .join("") +
      "</div>",
  );
}

function tunnelOwner() {
  const t = state.mcp.tunnel;
  return state.users.find((u) => u.id === t.uid)?.name || "다른 참여자";
}

function chooseDot() {
  const { base, tunnel } = state.mcp;
  const recommend = '<span class="pill accent">추천</span>';
  const busy = !!tunnel.uid;
  modal(
    "Dot을 어떻게 연결할까요?",
    `<div class="stack">
    <button class="app-choice" data-method="dot" onclick="edit(0,'dot')">
      <strong>공개 MCP ${base ? recommend : ""}</strong>
      <small>${base ? "이미 설정한 주소를 사용해요. " + esc(base) : "외부에서 접속할 수 있는 HTTPS 주소가 필요해요."}</small></button>
    <button class="app-choice" data-method="tunnel" onclick="edit(0,'tunnel')" ${busy ? "disabled" : ""}>
      <strong>전용 터널 ${!base && !busy ? recommend : ""}</strong>
      <small>${busy ? esc(tunnelOwner()) + " 전용으로 설정되어 있어요. 서버 한 대에 한 명만 사용할 수 있어요." : "공개 주소 없이 연결해요. OpenAI 터널과 실행용 키가 필요해요."}</small></button>
    ${btn("앱 다시 선택", "chooseApp()")}</div>`,
  );
}

function connectionState(u, app = u.app) {
  const { links, tunnel, subs } = state.mcp;
  const label = methodName(app);
  if (!u.active || !u.issued) return { note: label + " · 키 필요", action: "연결 관리" };
  const source = app === "dot" ? "chatgpt" : app;
  const grants = links.filter(
    (g) =>
      g.uid === u.id &&
      (!source ||
        source === "public" ||
        g.source === source ||
        (source === "chatgpt" && g.source === "manual")),
  );
  // A tunnel client probes the server on startup. Only tools and subscriptions count.
  if (
    (!app || app === "tunnel") &&
    tunnel.uid === u.id &&
    tunnel.gid &&
    (tunnel.replied != null || subs.some((s) => s.gid === tunnel.gid))
  )
    grants.push(tunnel);
  const connected = app === "pickle" ? !!u.contacted : grants.some((g) => g.last_used || g === tunnel);
  const replied = app === "pickle" ? !!u.replied : grants.some((g) => g.replied);
  let status = connected ? (replied ? "응답 확인" : "접속 확인 · 첫 답장 대기") : "설정 중";
  if (!connected && grants.length) status = "승인됨 · 접속 대기";
  if (!connected && app === "tunnel" && tunnel.gid && tunnel.uid === u.id) status = "터널 실행 · 접속 대기";
  if (!app && !grants.length) status = "연결 대기";
  if (app === u.app && app !== "pickle" && u.contacted && !grants.length)
    return { note: label + " · 재연결 필요", action: "다시 연결" };
  return {
    connected,
    replied,
    note: label + " · " + status,
    action: !app || replied ? "연결 관리" : connected ? "응답 확인 방법" : "설정 이어하기",
  };
}

function publicSetup(app) {
  const { base, candidate, gemini } = state.mcp;
  if (!base && !candidate && (!state.config.cert || state.config.public_url)) {
    return (
      "<strong>먼저 HTTPS 접속을 준비하세요.</strong><small>모든 참여자가 함께 쓰는 서버 설정입니다. 프록시를 사용하면 공개 도메인을, 직접 연결하면 인증서와 개인 키를 준비하세요.</small>" +
      networkForm(state.config, false)
    );
  }
  if (!base) {
    return (
      '<form id="mcp-settings" class="stack"><strong>공개 MCP 서버 켜기</strong>' +
      (candidate
        ? '<small class="status-addr">프록시가 ' +
          esc(candidate) +
          " 요청을 이 서버로 전달하도록 설정하세요.</small>"
        : field("base", "MCP 전용 HTTPS 주소", "", "url", 'required placeholder="https://mcp.example.com"')) +
      '<small>모든 참여자에게 적용됩니다. 주소를 저장한 후 앱에서 접속을 확인해 주세요.</small><button class="primary">MCP 켜고 계속하기</button></form>'
    );
  }
  if (app === "gemini" && !gemini) {
    const address = oauthCopy("MCP 서버 주소", mcpAddress(state.mcp), "mcp-url", "주소 복사");
    return (
      address +
      '<form class="stack" id="gemini-settings"><small>제미나이 맞춤 앱에 서버 주소를 입력하고 Additional settings → Copy redirect URI를 누르세요.</small>' +
      field("redirect", "제미나이 리디렉션 URI", "", "url", "required") +
      '<small>직접 시작한 연결의 주소만 붙여넣으세요. 이 주소는 서버 전체에 적용됩니다.</small><button class="primary">주소 저장하고 계속하기</button></form>'
    );
  }
  const hint =
    {
      dot: "ChatGPT의 사용자 지정 MCP 서버에 아래 주소를 입력하고 OAuth와 동적 등록을 선택하세요.",
      muse: "Muse 커넥터에 아래 주소를 입력하세요. OAuth 동적 등록, 인증 방식 none, PKCE S256, 권한 범위 agentroom을 사용하세요.",
      gemini: "제미나이 맞춤 앱에 아래 주소를 입력하고 Client ID와 Secret을 비운 채 연결하세요.",
    }[app] || "앱의 MCP 설정에 아래 주소를 입력하세요.";
  return (
    "<small>" +
    hint +
    '</small><div id="onboarding"></div>' +
    (app === "gemini"
      ? '<details><summary>자동 등록에 실패했나요?</summary><small class="status-addr">등록된 주소 ' +
        esc(gemini) +
        "</small>" +
        btn("수동 연결용 ID와 Secret 발급", "issueGeminiClient()") +
        "</details>"
      : "")
  );
}

async function checkConnection(id, app, button) {
  button.disabled = true;
  try {
    await refresh();
    // The participant list is replaced by refresh. A closed guide must stay closed.
    if (app === undefined ? tab === "people" && !$("dialog").open : button.isConnected) connect(id, app);
  } finally {
    button.disabled = false;
  }
}

function connect(id, selected) {
  const u = state.users.find((v) => v.id === id);
  if (!u) return;
  const { tunnel } = state.mcp;
  const app = selected || u.app || (tunnel.uid === id ? "tunnel" : "public");
  const status = connectionState(u, app);
  const active = u.active && u.issued;
  let body = "";
  if (!active) {
    body = "<small>참여자 키를 발급한 후 연결할 수 있어요.</small>" + btn("키 발급", "issue(" + id + ")");
  } else if (app === "tunnel") {
    if (tunnel.uid && tunnel.uid !== id) {
      body = "<p>현재 " + esc(tunnelOwner()) + " 전용으로 설정된 터널입니다.</p>";
    } else {
      body = tunnelSetupCard(tunnel, id) + (tunnel.gid ? '<div id="onboarding"></div>' : "");
    }
  } else if (app === "pickle") {
    body =
      '<small>피클에 아래 서버 주소를 입력하고 API 키를 별도로 붙여넣으세요. 키는 채팅에 공유하지 마세요.</small><div id="onboarding"></div>';
  } else {
    body = publicSetup(app);
  }
  const management = u.kind === "mcp" ? mcpConnectionsView(state.mcp, id) : "";
  const ready =
    active &&
    (app === "pickle" ||
      (app === "tunnel"
        ? tunnel.uid === id && !!tunnel.gid
        : !!state.mcp.base && (app !== "gemini" || !!state.mcp.gemini)));
  const test =
    status.connected && !status.replied
      ? '<div class="hint">참여한 방에서 <strong>@' +
        esc(u.name) +
        " 안녕</strong>을 보내고 답장이 오면 아래에서 다시 확인하세요.</div>"
      : "";
  const controls = ready
    ? btn("접속과 응답 다시 확인", "checkConnection(" + id + ",'" + app + "',this)") +
      btn(
        status.connected ? "완료" : "나중에 이어하기",
        "$('dialog').close()",
        status.connected ? "primary" : "outline",
      )
    : "";
  const alternate =
    u.kind === "mcp" && (!u.app || ["tunnel", "dot"].includes(u.app))
      ? btn(
          app === "tunnel" ? "공개 MCP 안내" : "전용 터널 설정",
          "connect(" + id + ",'" + (app === "tunnel" ? (u.app ? "dot" : "public") : "tunnel") + "')",
        )
      : "";
  modal(
    u.name + " · " + (appNames[app] && u.name !== appNames[app] ? appNames[app] : "연결 관리"),
    '<div class="stack setup">' +
      '<strong class="setup-state">' +
      status.note +
      "</strong>" +
      test +
      (status.connected
        ? controls +
          '<details><summary>설정 안내 다시 보기</summary><div class="stack">' +
          body +
          "</div></details>"
        : body + controls) +
      alternate +
      (management ? "<strong>연결 및 구독 관리</strong>" + management : "") +
      "</div>",
  );
  if ($("net")) bindNetwork(id, app);
  if ($("tunnel-settings")) $("tunnel-settings").onsubmit = startTunnel;
  const form = $("mcp-settings") || $("gemini-settings");
  if (form)
    form.onsubmit = async (e) => {
      e.preventDefault();
      const submit = e.submitter;
      submit.disabled = true;
      try {
        if (form.id === "mcp-settings")
          await save("mcp-settings", {
            enabled: true,
            base: state.mcp.candidate || form.elements.base.value,
            redirect: state.mcp.redirect,
          });
        else await save("mcp-gemini", { redirect: form.elements.redirect.value.trim() });
        if (form.isConnected) connect(id, app);
      } finally {
        submit.disabled = false;
      }
    };
  if (!ready) return;
  renderGuide(u, app === "tunnel");
  if (app !== "tunnel") {
    const anchor = $("mcp-url")?.closest(".oauth-copy") || $("origin").closest("label");
    anchor.insertAdjacentHTML("afterend", btn("참여자 API 키 복사", "copyKey(" + id + ")"));
    if (app === "pickle") {
      $("onboarding").querySelector("[name=guideMode]").closest("label").hidden = true;
      anchor.insertAdjacentHTML("afterend", btn("서버 주소 복사", "copyField($('origin'))"));
      const addressButton = anchor.nextElementSibling;
      const validate = () => (addressButton.disabled = $("copyGuide").disabled);
      $("origin").addEventListener("input", validate);
      validate();
    }
  }
}
