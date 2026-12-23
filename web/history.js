// Keep a contiguous range of room messages. Paging evicts the opposite edge.
const windowLimit = 200;
let historyVersion = 0, paging = false, paused = false, hasOlder = false;
const timelineNode = $("messages");

function resetHistory() {
  photoObserver.disconnect();
  historyVersion++;
  paging = paused = hasOlder = false;
  $("go-live").hidden = true;
}

function updateLiveButton() {
  const atBottom = feed.scrollHeight - feed.clientHeight - feed.scrollTop <= 2;
  $("go-live").hidden = !room || !!activeBoard || (!paused && atBottom);
}

function historyButtons() {
  $("older")?.remove();
  $("newer")?.remove();
  updateLiveButton();
  for (const older of [true, false]) {
    if (!(older ? hasOlder : paused)) continue;
    const btn = document.createElement("button");
    btn.id = older ? "older" : "newer";
    btn.className = "outline";
    btn.textContent = older ? "이전 메시지 불러오기" : "다음 메시지 불러오기";
    btn.onclick = () => pageHistory(older ? "older" : "newer");
    if (older) timelineNode.prepend(btn);
    else timelineNode.append(btn);
  }
}

function extendHistory(rows, older, live = false) {
  const prev = [...timelineNode.querySelectorAll("article")];
  const excess = Math.max(0, prev.length + rows.length - windowLimit);
  const anchor = older ? prev[0] : prev[excess];
  const top = anchor?.getBoundingClientRect().top;
  if (excess) {
    for (const el of older ? prev.slice(-excess) : prev.slice(0, excess)) {
      const photo = el.querySelector(".photo");
      if (photo) photoObserver.unobserve(photo);
      el.remove();
    }
  }
  if (!prev.length) timelineNode.replaceChildren();
  const articles = rows.map(message);
  if (older) {
    timelineNode.prepend(...articles);
    hasOlder = rows.length === 100;
    if (excess) paused = true;
  } else {
    timelineNode.append(...articles);
    if (excess || !prev.length) hasOlder = excess > 0 || rows.length === 100;
    if (!live) paused = rows.length === 100;
  }
  first = messageData.get(timelineNode.querySelector("article"))?.id || 0;
  latest = messageData.get(timelineNode.querySelector("article:last-of-type"))?.id || 0;
  historyButtons();
  if (anchor) feed.scrollTop += anchor.getBoundingClientRect().top - top;
  return articles;
}

async function pageHistory(direction, center = 0) {
  if (paging && direction !== "live") return;
  const version = ++historyVersion;
  paging = true;
  const path = "messages?room=" + room;
  try {
    if (direction === "around") {
      const result = await api(path + "&around=" + center);
      if (version !== historyVersion || !$("dialog").open || !$("find-form")) return;
      const rows = result.messages;
      photoObserver.disconnect();
      const articles = rows.map(message);
      timelineNode.replaceChildren(...articles);
      first = rows[0].id;
      latest = rows.at(-1).id;
      paused = result.newer;
      hasOlder = result.older;
      const target = articles[rows.findIndex(m => m.id === center)];
      target.classList.add("search-target");
      historyButtons();
      $("dialog").close();
      target.scrollIntoView({ block: "center" });
    } else if (direction === "live") {
      const rows = await api(path);
      if (version !== historyVersion) return;
      paused = false;
      photoObserver.disconnect();
      timelineNode.replaceChildren();
      extendHistory(rows, false, true);
      feed.scrollTop = feed.scrollHeight;
    } else {
      const older = direction === "older";
      const rows = await api(path + (older ? "&before=" + first : "&forward=1&after=" + latest));
      if (version !== historyVersion) return;
      extendHistory(rows, older);
    }
    initialized = true;
  } catch (err) {
    if (version === historyVersion) notify(err.message);
  } finally {
    if (version === historyVersion) paging = false;
  }
}

$("go-live").onclick = () => {
  if (paused || paging) return pageHistory("live");
  feed.scrollTop = feed.scrollHeight;
  updateLiveButton();
};
$("search-chat").innerHTML = icon("search");
$("search-chat").onclick = () => {
  const stamp = epoch;
  modal("대화 검색",
    '<form id="find-form" class="row"><input type="search" required maxlength="120" placeholder="이 방의 전체 대화 검색" aria-label="검색어">' +
    '<button class="primary">검색</button></form><p id="find-status" role="status"></p>' +
    '<div id="find-results"></div><button class="outline" id="find-more" hidden>이전 결과 보기</button>');
  const form = $("find-form"), field = form.querySelector("input");
  const results = $("find-results"), status = $("find-status"), more = $("find-more");
  let query, before, request = 0;
  field.focus();
  async function search() {
    const id = ++request;
    const current = () => stamp === epoch && id === request && form.isConnected && $("dialog").open;
    more.hidden = true;
    status.textContent = "검색 중…";
    try {
      let added = 0;
      do {
        const page = await api("messages/search", { room, query, before });
        if (!current()) return;
        before = page.before;
        for (const hit of page.hits) {
          const btn = document.createElement("button");
          const label = document.createElement("small");
          label.textContent = hit.name + " · " + new Date(hit.created * 1000).toLocaleString("ko-KR");
          const pos = hit.excerpt.toLowerCase().indexOf(query.toLowerCase());
          btn.append(label);
          if (pos >= 0) {
            const mark = document.createElement("mark");
            mark.textContent = hit.excerpt.slice(pos, pos + query.length);
            btn.append(hit.excerpt.slice(0, pos), mark, hit.excerpt.slice(pos + query.length));
          } else btn.append(hit.excerpt);
          btn.onclick = () => { if (stamp === epoch && form.isConnected) pageHistory("around", hit.id); };
          results.append(btn);
          added++;
        }
      } while (before && !added);
      more.hidden = !before;
      status.textContent = results.childElementCount
        ? "검색 결과 " + results.childElementCount + "개 표시 · 선택하면 해당 대화로 이동합니다."
        : "검색 결과가 없습니다.";
    } catch (err) {
      if (current()) status.textContent = err.message;
    }
  }
  form.onsubmit = e => {
    e.preventDefault();
    query = field.value.trim();
    if (!query) return;
    results.replaceChildren();
    before = 0;
    search();
  };
  more.onclick = search;
};
