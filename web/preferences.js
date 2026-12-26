const markdown = window.markdownit({ html: false, breaks: true, linkify: true }).disable("image");
markdown.linkify.set({ fuzzyLink: false, fuzzyEmail: false });
markdown.validateLink = url => /^(https?:\/\/|mailto:)/i.test(url);
markdown.renderer.rules.link_open = (tokens, i, options, env, renderer) => {
  tokens[i].attrSet("target", "_blank");
  tokens[i].attrSet("rel", "noopener noreferrer");
  return renderer.renderToken(tokens, i, options);
};
const messageData = new WeakMap();

const settingsKey = "dkst-chat:" + new URL(".", document.baseURI).pathname;
const chatOptions = {
  theme: { label: "테마", choices: { auto: "자동 · 기기 설정", light: "라이트", dark: "다크" }, initial: "auto" },
  size: { label: "대화 글자 크기", choices: { 13: "작게 · 13px", 15: "기본 · 15px", 17: "크게 · 17px", 19: "더 크게 · 19px", 22: "아주 크게 · 22px" }, initial: "15" },
  captureScale: { label: "스크롤 캡처 해상도", choices: { 1: "1× · 표준", 2: "2× · 레티나 (고해상도)" }, initial: "1" },
  captureFormat: { label: "스크롤 캡처 형식", choices: { png: "PNG", webp: "WebP" }, initial: "png" },
  autoplay: { label: "새 응답 TTS 자동 재생", choices: { off: "끄기", on: "켜기" }, initial: "off", speech: true },
  quality: { label: "서버 TTS 전송 품질", choices: { f32: "원본 · 32비트 PCM", s16: "표준 · 16비트 PCM (50%)", mulaw: "절약 · 8비트 μ-law (25%)" }, initial: "s16", speech: true },
  sttEngine: { label: "음성 입력(STT) 엔진", choices: { browser: "브라우저 STT (기본)", server: "서버 STT (Cohere)" }, initial: "browser", speech: true },
  sttSubmit: { label: "음성 인식 입력 방식", choices: { manual: "입력창에 입력 후 보내기 버튼으로 전송", auto: "발화 종료 시 자동 전송" }, initial: "manual", speech: true },
};
let preferences = {};
try {
  const stored = JSON.parse(localStorage.getItem(settingsKey));
  if (stored && typeof stored === "object" && !Array.isArray(stored)) preferences = stored;
} catch {}
for (const [key, option] of Object.entries(chatOptions)) {
  if (!Object.hasOwn(option.choices, preferences[key])) preferences[key] = option.initial;
}
function applySettings() {
  applyTheme(preferences.theme);
  document.documentElement.style.setProperty("--chat-size", preferences.size + "px");
}
applySettings();

function orderedChips() {
  const list = agents();
  if (!list.length) return [];
  const order = preferences.chips?.[room]?.order;
  const rank = new Map(Array.isArray(order) ? order.map((id, i) => [id, i]) : []);
  return [{id: 0, name: "전체"}, ...list].sort((a, b) =>
    (rank.get(a.id) ?? Infinity) - (rank.get(b.id) ?? Infinity));
}

function chipSettings(chips) {
  if (!chips.length) return "";
  const { hidden, hiddenTickets } = preferences.chips?.[room] || {};
  return '<section id="chip-settings"><strong>이 방의 에이전트 칩</strong>' +
    '<small>화살표로 순서를 바꾸세요. 자유발언권이 남아 있으면 칩 오른쪽 위에 티켓이 표시됩니다.</small>' +
    '<div id="chip-list">' + chips.map(({id, name}) => {
      const label = "@" + esc(name);
      const toggle = (key, title, disabled) =>
        '<label class="check"><input type="checkbox" data-option="' + key + '" aria-label="' +
        label + " " + title + '" ' + (Array.isArray(disabled) && disabled.includes(id) ? "" : "checked") +
        '>' + title + '</label>';
      return '<div class="row" data-id="' + id + '"><div class="chip-options"><span>' + label + '</span>' +
        (id ? '<div class="row wrap">' + toggle("progress", "진행 표시", hidden) +
          toggle("ticket", "티켓 표시", hiddenTickets) + '</div>' : "") + '</div>' +
        '<button type="button" aria-label="' + label + ' 위로">↑</button>' +
        '<button type="button" aria-label="' + label + ' 아래로">↓</button></div>';
    }).join("") + "</div></section>";
}

function settingsDialog() {
  hideMenu();
  const fields = Object.entries(chatOptions)
    .filter(([, option]) => !option.speech || !isAgent())
    .map(([key, option]) => select(key, option.label, option.choices, preferences[key])).join("");
  const settingsRoom = room;
  const chips = isAgent() ? [] : orderedChips();
  modal("채팅 설정", chipSettings(chips) + fields + (isAgent() ? "" :
    "<small>자동 재생은 현재 채팅방에서 새로 받은 응답만 읽습니다. 화면 잠금이나 브라우저 정책에 따라 재생이 제한될 수 있습니다. 품질의 %는 원본 대비 전송량입니다.</small>") +
    "<small>이 브라우저에 저장됩니다.</small>", values => {
    const bottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 80;
    Object.assign(preferences, values);
    if (chips.length) {
      const rows = [...$("chip-list").children];
      const id = row => Number(row.dataset.id);
      const unchecked = key => rows.filter(row => row.querySelector('[data-option="' + key + '"]:not(:checked)')).map(id);
      preferences.chips = { ...preferences.chips, [settingsRoom]: {
        order: rows.map(id),
        hidden: unchecked("progress"),
        hiddenTickets: unchecked("ticket"),
      }};
      renderChips();
    }
    applySettings();
    updateClearButton?.();
    if (bottom) feed.scrollTop = feed.scrollHeight;
    if (values.autoplay === "on") enableAudio();
    else if (values.autoplay === "off") stopSpeech();
    try { localStorage.setItem(settingsKey, JSON.stringify(preferences)); }
    catch { notify("설정이 이번 세션에만 적용됩니다."); }
  });
  if (!chips.length) return;
  const list = $("chip-list");
  function updateButtons() {
    for (const row of list.children) {
      const [up, down] = row.querySelectorAll("button");
      up.disabled = !row.previousElementSibling;
      down.disabled = !row.nextElementSibling;
    }
  }
  list.onclick = event => {
    const button = event.target.closest("button");
    if (!button) return;
    const row = button.parentElement;
    if (button === row.lastElementChild) row.nextElementSibling.after(row);
    else row.previousElementSibling.before(row);
    updateButtons();
    button.focus();
  };
  updateButtons();
}

function downloadChat(blob, name) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 60000);
}

// Limit both canvas dimensions and pixel memory without reducing the requested scale.
function captureHeight(width, scale) {
  return Math.floor(Math.min(15000 / scale, 14000000 / (width * scale * scale)));
}

function captureClone(node, articles) {
  const width = node.offsetWidth;
  const clone = node.cloneNode(!articles);
  clone.removeAttribute("id");
  Object.assign(clone.style, {
    position: "fixed", top: "0", left: -width * 2 + "px", width: width + "px",
    background: getComputedStyle(document.documentElement).getPropertyValue("--bg"),
  });
  if (articles) {
    Object.assign(clone.style, { paddingBlock: "18px", display: "flex", flexDirection: "column" });
    clone.append(...articles.map(el => el.cloneNode(true)));
  } else {
    clone.querySelector(".post-detail-top").remove();
    clone.querySelector("#post-comments")?.remove();
  }
  return clone;
}

async function captureImage(source, start, end, scale, format) {
  const clone = source.cloneNode(true);
  const width = parseInt(clone.style.width, 10);
  document.body.append(clone);
  try {
    await Promise.all([...clone.querySelectorAll("img")].map(img => img.decode()));
    const y = Math.floor(start * clone.scrollHeight);
    const height = Math.floor(end * clone.scrollHeight) - y;
    if (height > captureHeight(width, scale)) throw Error("화면 크기가 변경되었습니다. 내보내기를 다시 열어 주세요.");
    const canvas = await html2canvas(clone, { scale, logging: false, height, width, y });
    const mime = "image/" + format;
    const blob = await new Promise(resolve => canvas.toBlob(resolve, mime, 0.95));
    canvas.width = canvas.height = 0;
    if (!blob) throw Error("이미지를 만들 수 없습니다.");
    if (blob.type !== mime) throw Error("이 브라우저는 WebP 저장을 지원하지 않습니다. 채팅 설정에서 PNG를 선택하세요.");
    return blob;
  } finally {
    clone.remove();
  }
}

function formatMarkdownExport(title, items, exportedAt = new Date()) {
  const pad = n => String(n).padStart(2, "0");
  const days = ["일", "월", "화", "수", "목", "금", "토"];
  const datePart = d => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
  const timePart = d => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  const dateTime = d => `${datePart(d)} ${timePart(d)}`;
  const dayHeading = d => `${d.getFullYear()}년 ${d.getMonth() + 1}월 ${d.getDate()}일 (${days[d.getDay()]})`;

  const dates = items.map(x => new Date(x.m.created * 1000));
  const first = dates[0], last = dates[dates.length - 1];
  const period = !first ? "" : dateTime(first) === dateTime(last)
    ? dateTime(first)
    : datePart(first) === datePart(last)
      ? `${datePart(first)} ${timePart(first)} ~ ${timePart(last)}`
      : `${dateTime(first)} ~ ${dateTime(last)}`;
  const participants = [...new Set(items.map(x => x.m.name).filter(Boolean))];

  const meta = [
    `> **내보낸 시각:** ${dateTime(exportedAt)}  `,
    period ? `> **대화 기간:** ${period}  ` : "",
    `> **메시지:** ${items.length}개` + (participants.length ? ` · **참여자:** ${participants.join(", ")}` : ""),
  ].filter(Boolean).join("\n");

  const blocks = [`# ${title}`, meta];
  let currentDay = "";
  for (let i = 0; i < items.length; i++) {
    const { m, photo } = items[i];
    const d = dates[i];
    const dayKey = datePart(d);
    if (dayKey !== currentDay) {
      blocks.push("---", `## 📅 ${dayHeading(d)}`);
      currentDay = dayKey;
    } else {
      blocks.push("---");
    }
    const badge = m.discussion ? " `토론`" : "";
    const parts = [`### ${m.name}${badge} · \`${timePart(d)}\``];
    if (photo) parts.push(`![첨부 이미지](${photo})`);
    const body = (m.text || "").trim();
    if (body) parts.push(body);
    blocks.push(parts.join("\n\n"));
  }
  return blocks.join("\n\n") + "\n";
}

async function exportDialog() {
  hideMenu();
  const articles = [...$("messages").querySelectorAll("article")];
  if (!articles.length) return notify("내보낼 메시지가 없습니다.");
  const photos = [...timelineNode.querySelectorAll(".photo:not([src])")];
  if (photos.length) {
    notify("내보낼 첨부 이미지를 불러오고 있습니다.");
    for (const photo of photos) {
      if (!photo.isConnected || activeBoard) return;
      await loadPhoto(photo);
    }
    if (!articles[0].isConnected || activeBoard || $("dialog").open) return;
  }
  const title = $("title").textContent;
  showExport({
    title, node: timelineNode, articles,
    markdownText: () => formatMarkdownExport(title, articles.map(el => ({
      m: messageData.get(el),
      photo: el.querySelector(".photo")?.src || "",
    }))),
  });
}

function exportPost(post) {
  const date = new Date(post.created * 1000).toLocaleString("ko-KR");
  showExport({
    title: post.title, node: document.querySelector(".post-detail"),
    markdownText: () => `# ${post.title}\n\n> ${post.name} · ${date}\n\n${post.text}\n`,
  });
}

function showExport({ title, node, articles, markdownText }) {
  const option = chatOptions.captureScale;
  const format = preferences.captureFormat;
  const source = captureClone(node, articles);
  document.body.append(source);
  const pageHeight = source.scrollHeight;
  const pageWidth = source.offsetWidth;
  source.remove();
  const name = Array.from(title).slice(0, 60).join("").replace(/[\\/:*?"<>|]/g, "_") + "-" + new Date().toISOString().slice(0, 10);
  const summary = articles
    ? "<p>현재 불러온 메시지 " + articles.length + "개를 저장합니다.</p>" +
      ($("older") || paused ? "<p>현재 표시 범위 밖의 대화는 포함되지 않습니다. 최대 200개씩 저장할 수 있습니다.</p>" : "")
    : "<p>" + esc(title) + "</p>";
  modal(articles ? "대화 내보내기" : "게시물 내보내기",
    summary +
    '<div class="stack"><button class="outline" id="save-md">마크다운 원문 (.md)</button>' +
    select("exportScale", option.label, option.choices, preferences.captureScale) +
    '<small>2×는 가로와 세로가 각각 두 배입니다. 메모리가 부족하면 1×를 선택하세요.</small>' +
    '<div id="capture-pages" class="stack"></div>' +
    (articles ? "<small>대화는 서버에 자동 만료 없이 보관되며 100개씩 표시됩니다.</small>" : "") + "</div>");
  $("save-md").onclick = () => {
    const md = markdownText();
    downloadChat(new Blob([md], { type: "text/markdown;charset=utf-8" }), name + ".md");
    $("dialog").close();
  };
  const picker = $("dialog").querySelector('[name="exportScale"]');
  const list = $("capture-pages");
  picker.onchange = () => {
    const scale = Number(picker.value);
    const pages = Math.ceil(pageHeight / captureHeight(pageWidth, scale));
    list.innerHTML = (pages > 1 ? "<small>긴 내용은 " + pages + "장으로 나눕니다. 저장할 구간을 선택하세요.</small>" : "") +
      Array.from({ length: pages }, (_, i) =>
        '<button class="primary save-image" data-page="' + i + '">프로필 포함 스크롤 캡처 ' +
        (pages > 1 ? (i + 1) + "/" + pages + " " : "") + "(." + format + ")</button>").join("");
    const buttons = list.querySelectorAll(".save-image");
    for (const btn of buttons) btn.onclick = async () => {
      const page = Number(btn.dataset.page);
      picker.disabled = true;
      buttons.forEach(b => b.disabled = true);
      try {
        const blob = await captureImage(source, page / pages, (page + 1) / pages, scale, format);
        if (!btn.isConnected) return;
        downloadChat(blob, name + "-" + scale + "x" + (pages > 1 ? "-" + (page + 1) : "") + "." + format);
        if (pages === 1) $("dialog").close();
        else btn.className = "outline save-image";
      } catch (err) { notify("캡처 실패 · " + err.message); }
      finally {
        picker.disabled = false;
        buttons.forEach(b => b.disabled = false);
      }
    };
  };
  picker.onchange();
}
