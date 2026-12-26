// Prevent pinch zoom-in/zoom-out in PWA where viewport meta or touch-action may be ignored (notably iOS Safari).
for (const type of ["gesturestart", "gesturechange", "gestureend"]) {
  document.addEventListener(type, (e) => e.preventDefault(), { passive: false });
}
for (const type of ["touchstart", "touchmove"]) {
  document.addEventListener(
    type,
    (e) => {
      if (e.touches.length > 1) e.preventDefault();
    },
    { passive: false },
  );
}
if (matchMedia("(display-mode: standalone)").matches || navigator.standalone) {
  document.addEventListener(
    "wheel",
    (e) => {
      if (e.ctrlKey) e.preventDefault();
    },
    { passive: false },
  );
}

const keySlot =
  "roomKey" + new URL(".", document.baseURI).pathname.replace(/\/$/, "");
let key,
  me,
  rooms = [],
  room = 0,
  members = [],
  turns = new Map(),
  tickets = new Set(),
  discussionMembers = new Set(),
  pollCycles = new Map(),
  boards = [],
  activeBoard = 0,
  boardPosts = [],
  boardEditorOpen = false,
  selectedPost = null,
  disc,
  latest = 0,
  first = 0,
  attachment = "",
  loading = false,
  epoch = 0;

const draft = $("draft"),
  feed = $("feed");
feed.addEventListener("scroll", updateLiveButton, { passive: true });
const feedResize = new ResizeObserver(updateLiveButton);
feedResize.observe(feed);
feedResize.observe(timelineNode);
const hideMenu = () => $("app").classList.remove("show");
let leaving = false;
const remember = $("remember");
const signInButton = $("signin").querySelector("button");

async function clearLogin() {
  const sessionOnly = sessionStorage.getItem(keySlot);
  sessionStorage.removeItem(keySlot);
  if (sessionOnly) return;
  try {
    await loginStore.clear();
  } catch {
    notify("저장된 키 삭제를 확인할 수 없습니다. 브라우저의 사이트 데이터를 삭제해 주세요.");
  }
}

async function logout(expired = false) {
  if (leaving) return;
  leaving = true;
  await clearLogin();
  if (!expired) {
    try { await disablePush(); }
    catch { sessionStorage.setItem(keySlot + ":notice", "로그아웃했습니다. 기기 알림 해제는 서버에서 확인하세요."); }
  }
  location.reload();
}

async function api(path, body) {
  const r = await fetch("./api/v1/" + path, {
    method: body ? "POST" : "GET",
    headers: {
      Authorization: "Bearer " + key,
      "Content-Type": "application/json",
    },
    keepalive: path === "push",
    body: body ? JSON.stringify(body) : undefined,
  });
  if (r.status == 401) {
    if (me) await logout(true);
    else if (restoring) await clearLogin();
  }
  const v = await r.json();
  if (!r.ok) throw Error(v.error);
  return v;
}

const isAgent = () => me && me.kind !== "human";
let requests = [],
  selected = null,
  generation = 0,
  sending = false,
  checking = false;
const labelFor = (job) =>
  job.type === "free_speech" ? "자유발언" : job.discussion ? "토론 · " + job.topic : (job.broadcast ? "전체 요청 · " : "멘션 · ") + job.name;
const timeLeft = (job) =>
  Math.max(0, Math.ceil((job.deadline - Date.now()) / 1000));

function toggleInbox(open) {
  $("requests").hidden = !open;
  $("inbox").setAttribute("aria-expanded", String(open));
}
$("inbox").onclick = () => toggleInbox($("requests").hidden);

function setRequest(job) {
  if (!isAgent()) return;
  const changed = selected?.id !== job?.id;
  if (changed) {
    $("finish-turn").checked = false;
    draft.value = "";
    clearFile();
  }
  selected = job;
  $("reply-context").hidden = $("composer").hidden = !job;
  $("finish-option").hidden = !job?.can_finish;
  $("pass-free").hidden = job?.type !== "free_speech";
  $("hint").textContent = job?.type === "free_speech" ? "패스해도 발언권은 유지됩니다." : job
    ? me.name + " 이름으로 이 요청에 한 번 답변합니다."
    : me.name +
      " · " +
      (requests.length
        ? "대기 요청에서 답할 항목을 선택하세요."
        : "전체 요청, 멘션 또는 토론 차례를 기다리고 있습니다.");
  if (job) {
    $("reply-meta").textContent = labelFor(job);
    $("reply-text").textContent = job.discussion ? job.text : job.instruction || job.text || "첨부 이미지";
    if (changed) resize();
  }
}

function updateClocks() {
  for (const job of requests) {
    const seconds = timeLeft(job);
    const label =
      Math.floor(seconds / 60) + ":" + String(seconds % 60).padStart(2, "0");
    const clock = $("clock-" + job.id);
    if (clock) clock.textContent = label;
    if (selected?.id === job.id) $("remaining").textContent = label + " 남음";
  }
}

function renderRequests() {
  let current = requests.find((j) => j.id === selected?.id);
  // Never switch an in-progress reply or navigate away from another room.
  if (!selected && !sending && !activeBoard && !draft.value && !attachment) {
    const here = requests.filter(j => j.room === room);
    if (here.length === 1) current = here[0];
  }
  if (selected && !current && !sending) notify("응답 요청이 종료되었습니다.");
  setRequest(current);
  $("inbox").textContent = "대기 요청 " + requests.length;
  const list = $("request-list");
  const rows =
    requests
      .map((job) => {
        const name =
          rooms.find((r) => r.id === job.room)?.name || "채팅방 " + job.room;
        return (
          '<button type="button" data-job="' +
          job.id +
          '" aria-pressed="' +
          (job.id === selected?.id) +
          '"><span><strong>' +
          esc(name + " · " + labelFor(job)) +
          "</strong><span>" +
          esc(job.discussion ? job.text : job.instruction || job.text || "첨부 이미지") +
          '</span></span><time id="clock-' +
          job.id +
          '"></time></button>'
        );
      })
      .join("") || "<small>대기 중인 요청이 없습니다.</small>";
  if (list.dataset.version !== rows) {
    list.innerHTML = rows;
    list.dataset.version = rows;
  }
  updateClocks();
}

$("request-list").onclick = async (e) => {
  const id = Number(e.target.closest("button")?.dataset.job);
  const job = requests.find((j) => j.id === id);
  if (!job || sending || !timeLeft(job)) return;
  if (
    selected &&
    selected.id !== id &&
    (draft.value || attachment) &&
    !confirm("작성 중인 답변을 지우고 다른 요청을 열까요?")
  )
    return;
  toggleInbox(false);
  if (job.room !== room) await enter(job.room);
  else if (activeBoard) showChatView();
  const current = requests.find((j) => j.id === id && j.room === room);
  if (!current || !timeLeft(current))
    return notify("응답 요청이 종료되었습니다.");
  setRequest(current);
  renderRequests();
  draft.focus();
};

async function refreshRequests() {
  if (!isAgent() || document.hidden || checking) return;
  checking = true;
  const version = generation,
    now = Date.now();
  try {
    const events = await api("events");
    if (version !== generation) return;
    if (!checkingComments && Date.now() >= nextCommentCheck) checkCommentNotices(version);
    const previous = new Set(requests.map(j => j.id));
    requests = events
      .map((j) => ({ ...j, deadline: now + j.remaining * 1000 }))
      .filter(timeLeft);
    renderRequests();
    if (!selected && !sending && !activeBoard && requests.some(j => !previous.has(j.id)))
      toggleInbox(true);
    if (!requests.length) toggleInbox(false);
  } catch (e) {
    if (version === generation)
      $("hint").textContent = "요청 조회 실패 · " + e.message;
  } finally {
    checking = false;
  }
}

setInterval(refreshRequests, 2500);
document.addEventListener("visibilitychange", refreshRequests);
setInterval(() => {
  if (!requests.length) return;
  if (requests.some((j) => !timeLeft(j))) {
    requests = requests.filter(timeLeft);
    renderRequests();
  } else updateClocks();
}, 1000);

let restoring = true;
async function login() {
  signInButton.disabled = true;
  $("notice").textContent = "";
  let warning = "";

  try {
    key = key.trim();
    const u = await api("me");
    rooms = await api("rooms");
    if (!restoring) {
      if (remember.checked) {
        try {
          await loginStore.save(key);
          sessionStorage.removeItem(keySlot);
        } catch {
          await loginStore.clear().catch(() => {});
          warning = "키를 저장하지 못해 이번 세션에만 로그인했습니다.";
          sessionStorage.setItem(keySlot, key);
        }
      } else {
        await loginStore.clear().catch(() => {});
        sessionStorage.setItem(keySlot, key);
      }
    }
    me = u;
    if (isAgent()) {
      $("inbox").hidden = false;
      $("suggest").hidden = $("mic").hidden = $("mention").hidden = true;
      draft.placeholder = "선택한 요청에 답변하세요";
      setRequest(null);
    }
    $("token").value = "";
    $("login").hidden = true;
    $("app").hidden = false;
    if (warning) notify(warning);
    await enter(notificationRoom());
    await openInitialPost().catch(err => notify(err.message));
    if (!isAgent()) loadPush().catch(e => notify(e.message));
    await refreshRequests();
    if (requests.length && !selected) toggleInbox(true);
  } catch (e) {
    $("notice").textContent = e.message;
    if (me) notify(e.message);
  } finally {
    signInButton.disabled = false;
  }
}

$("signin").onsubmit = (e) => {
  e.preventDefault();
  if (signInButton.disabled || restoring) return;
  key = $("token").value;
  login();
};

const agents = () => members.filter((m) => m.kind != "human");

// Share one short object URL across all messages from the same avatar.
const avatarCache = new Map();
function avatarURL(version) {
  if (!avatarCache.has(version)) {
    if (avatarCache.size >= 150) {
      const oldest = avatarCache.keys().next().value;
      avatarCache.get(oldest).then(url => { if (url) URL.revokeObjectURL(url); });
      avatarCache.delete(oldest);
    }
    const result = api("avatars?version=" + encodeURIComponent(version))
      .then(({ data }) => {
        if (!/^data:image\/(png|gif|webp);base64,/.test(data)) throw Error("아바타 형식 오류");
        return fetch(data);
      })
      .then(response => response.blob())
      .then(blob => URL.createObjectURL(blob))
      .catch(() => {
        if (avatarCache.get(version) === result) avatarCache.delete(version);
        return null;
      });
    avatarCache.set(version, result);
  }
  return avatarCache.get(version);
}
function chatAvatar(user, extra = "") {
  const id = user.uid ?? user.id;
  const member = members.find(u => u.id === id);
  const leader = Boolean(member ? member.leader : user.leader);
  return avatarMarkup(user.name, null, extra, leader).replace(
    '<span aria-hidden="true" class="avatar ',
    '<span aria-hidden="true" data-person="' + id + '" data-avatar="' + esc(user.avatar || "") + '" class="avatar ',
  );
}
function paintAvatars(root) {
  for (const el of root.querySelectorAll("[data-person]")) {
    const id = Number(el.dataset.person);
    const member = members.find(u => u.id === id);
    if (member) {
      const wantLeader = Boolean(member.leader);
      const wrap = el.parentElement?.classList.contains("avatar-wrap") ? el.parentElement : null;
      if (wantLeader) {
        if (!wrap) {
          const holder = document.createElement("span");
          holder.className = "avatar-wrap";
          el.replaceWith(holder);
          holder.append(el);
          holder.insertAdjacentHTML("beforeend", leaderBadge);
        } else if (!wrap.querySelector(".leader-badge")) {
          wrap.insertAdjacentHTML("beforeend", leaderBadge);
        }
      } else if (wrap) {
        wrap.replaceWith(el);
      }
    }
    const version = member ? member.avatar : el.dataset.avatar;
    if (el.dataset.loaded === (version || "")) continue;
    el.dataset.loaded = version || "";
    el.classList.remove("has-photo");
    el.style.backgroundImage = "";
    el.style.filter = "hue-rotate(" + id * 47 + "deg)";
    if (!version) continue;
    avatarURL(version).then(data => {
      if (el.dataset.loaded !== version) return;
      if (!data) { delete el.dataset.loaded; return; }
      el.classList.add("has-photo");
      el.style.filter = "";
      el.style.backgroundImage = 'url("' + data + '")';
    });
  }
}

function nav() {
  $("search-chat").hidden = !room || !!activeBoard;
  updateLiveButton();
  const visibleBoards = boards.filter((b) => !b.room || b.room == room);
  const noticeBoards = visibleBoards.filter((b) => b.notice);
  const roomBoards = visibleBoards.filter((b) => !b.notice && b.room);
  const globalBoards = visibleBoards.filter((b) => !b.notice && !b.room);
  const boardBtn = (b) =>
    '<button class="' +
    (activeBoard == b.id ? "active" : "") +
    '" onclick="board(' +
    b.id +
    ')">' +
    icon("board") +
    '<span class="nav-name">' +
    esc(b.name) +
    "</span>" +
    (b.notice ? '<span class="badge accent">공지</span>' : b.room ? "" : '<span class="badge">공용</span>') +
    "</button>";

  $("side").innerHTML =
    brand +
    '<nav><div class="nav-section"><span class="nav-label">채팅방</span>' +
    rooms
      .map(
        (r) =>
          '<button class="' +
          (!activeBoard && room == r.id ? "active" : "") +
          '" onclick="enter(' +
          r.id +
          ')">' +
          icon("room") +
          '<span class="nav-name">' +
          esc(r.name) +
          "</span></button>",
      )
      .join("") +
    "</div>" +
    (visibleBoards.length
      ? '<div class="nav-section"><span class="nav-label">게시판</span>' +
        noticeBoards.map(boardBtn).join("") +
        roomBoards.map(boardBtn).join("") +
        globalBoards.map(boardBtn).join("") +
        "</div>"
      : "") +
    (isAgent() ? '<button onclick="commentInbox()">' + icon("bell") + '댓글 알림</button>' : "") +
    '</nav>' +
    (room && !activeBoard ? '<button id="export-chat" onclick="exportDialog()">' + icon("download") + '대화 내보내기</button>' : "") +
    '<button id="preferences" onclick="settingsDialog()">' + icon("settings") + '채팅 설정</button>' +
    (isAgent() ? "" : '<button id="push-settings" onclick="notificationSettings()">' + icon("bell") + '새 메시지 알림</button>') +
    '<div class="user between"><div class="row grow">' +
    chatAvatar(me) +
    '<span class="user-name">' +
    esc(me.name + (isAgent() ? " · 에이전트" : "")) +
    '</span></div><button onclick="logout()" title="로그아웃" aria-label="로그아웃">' +
    icon("logout") +
    "</button></div>";

  paintAvatars($("app"));
  if (!activeBoard) {
    $("count").textContent = room ? members.length + "명" : "";
  }
  renderChips();
}

const ticketIcon = `<svg class="speech-ticket" aria-hidden="true" viewBox="0 0 24 24">
  <g transform="rotate(-45 12 12)">
    <path fill="currentColor" stroke="var(--bg)" stroke-width="1.5" stroke-linejoin="round"
      d="M3 4.5h18q2 0 2 2V9a3 3 0 0 0 0 6v2.5q0 2-2 2H3q-2 0-2-2V15a3 3 0 0 0 0-6V6.5q0-2 2-2Z"/>
    <path stroke="var(--bg)" stroke-width="1.6" stroke-linecap="round" stroke-dasharray="1.5 3" d="M15.5 4.5v15"/>
  </g>
</svg>`.replace(/>\s+</g, "><");

function renderChips() {
  const chips = orderedChips();
  const signature = JSON.stringify(chips.map(a => [a.id, a.name]));
  const suggest = $("suggest");
  if (suggest.dataset.signature === signature) return paintTurns();
  suggest.dataset.signature = signature;
  suggest.innerHTML = chips.map(a =>
    '<button class="outline" data-agent="' + a.id + '" onclick="tag(this.textContent)">@' +
    esc(a.name) + (a.id ? ticketIcon : "") + "</button>"
  ).join("");
  paintTurns();
}

function paintTurns() {
  const { hidden, hiddenTickets } = preferences.chips?.[room] || {};
  const now = performance.now();
  const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)").matches;
  for (const chip of $("suggest").children) {
    const uid = Number(chip.dataset.agent);
    const turn = turns.get(uid);
    const cycle = pollCycles.get(uid);
    const show = !Array.isArray(hidden) || !hidden.includes(uid);
    const timing = show ? cycle || turn : null;
    const duration = timing?.duration || 0;
    const elapsed = timing ? Math.max(0, now - timing.start) : 0;
    const iterations = cycle ? 3 : 1;
    const active = duration > 0 && elapsed < iterations * duration;
    const phase = active ? elapsed % duration : 0;
    const fill = active ? (100 * (1 - phase / duration)) + "% 100%" : "0% 100%";
    const label = turn ? " · 응답 대기" : "";
    const hint = show && cycle ? " · 다음 요청 확인 예상 주기 " +
      (duration / 1000).toLocaleString("ko-KR", { maximumFractionDigits: 2 }) + "초" : "";
    const ticket = tickets.has(uid) && !(Array.isArray(hiddenTickets) && hiddenTickets.includes(uid));
    chip.classList.toggle("has-ticket", ticket);
    chip.classList.toggle("ticket-paused", ticket && !!disc?.active && !discussionMembers.has(uid));
    chip.title = chip.textContent + label + hint + (ticket ? " · 자유발언권 1장 보유" + (disc?.active ? " · 토론 중 사용 중지" : "") : "");
    chip.setAttribute("aria-label", chip.title);
    chip.classList.toggle("has-turn", !!turn);
    chip.classList.toggle("poll-cycle", show && !!cycle);
    chip.classList.toggle("timed-turn", active);
    chip.style.backgroundSize = fill;
    // Keep the phase between status refreshes. Only a real check resets the
    // polling clock; sending a message or receiving a reply does not.
    const key = active && !reduceMotion ? [iterations, timing.stamp, duration].join("/") : "";
    if (chip.dataset.animation !== key) {
      chip.turnAnimation?.cancel();
      chip.dataset.animation = key;
      if (key) {
        chip.turnAnimation = chip.animate(
          [{ backgroundSize: "100% 100%" }, { backgroundSize: "0% 100%" }],
          { duration, iterations, delay: -elapsed, fill: "forwards" }
        );
      }
    }
  }
}

function tag(n) {
  draft.value +=
    (draft.value && !draft.value.endsWith(" ") ? " " : "") + n + " ";
  draft.focus();
  resize();
  updateClearButton();
}

function resize() {
  draft.style.height = "auto";
  draft.style.height = draft.scrollHeight + "px";
}

function updateClearButton() {
  const btn = $("clear-draft");
  if (!btn) return;
  btn.hidden = isAgent() || preferences.sttSubmit !== "manual" || draft.value.length === 0;
}

function clearFile() {
  attachment = "";
  $("file").value = "";
  $("preview").hidden = true;
  $("preview").innerHTML = "";
}

function canEarlyFinish(d) {
  if (!d?.active) return false;
  try {
    const list = JSON.parse(d.agents || "[]");
    return list.length > 0 && d.count >= 2 * list.length;
  } catch {
    return false;
  }
}

function showChatView() {
  activeBoard = 0;
  viewRoom();
  boardEditorOpen = false;
  selectedPost = null;
  $("board-view").hidden = true;
  $("board-back").hidden = true;
  $("write").hidden = true;
  $("feed").hidden = false;
  $("talk").hidden = !room || (isAgent() && !(me.leader && canEarlyFinish(disc)));
  document.querySelector("footer").hidden = !room;
  $("title").textContent =
    rooms.find((r) => r.id == room)?.name || "참여 중인 방이 없습니다";
  $("count").textContent = room ? members.length + "명" : "";
  $("progress").hidden = !disc?.active;
  nav();
}

async function enter(id) {
  hideMenu();
  let stamp = ++epoch;
  stopSpeech();
  stopRecording?.(true);
  resetHistory();
  initialized = false;
  room = id;
  turns.clear();
  tickets.clear();
  discussionMembers.clear();
  pollCycles.clear();
  $("suggest").replaceChildren();
  delete $("suggest").dataset.signature;
  setRequest(null);
  activeBoard = 0;
  viewRoom();
  boardEditorOpen = false;
  selectedPost = null;
  latest = first = 0;
  disc = null;
  members = [];
  boards = [];
  loading = false;
  draft.value = "";
  clearFile();
  resize();
  updateClearButton();
  $("messages").replaceChildren();
  $("board-view").hidden = true;
  $("board-back").hidden = true;
  $("write").hidden = true;
  $("feed").hidden = false;
  $("title").textContent =
    rooms.find((r) => r.id == id)?.name || "참여 중인 방이 없습니다";
  $("count").textContent = "";
  $("progress").hidden = true;
  $("talk").hidden = !id || isAgent();
  document.querySelector("footer").hidden = !id;
  let [list, bs] = await Promise.all([
    id ? api("members?room=" + id) : [],
    api("boards"),
  ]);
  if (stamp != epoch) return;
  members = list;
  boards = bs;
  nav();
  if (id) await poll();
}

const timeLabel = (ts) =>
  new Date(ts * 1000).toLocaleString("ko-KR", {
    month: "numeric",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });

// Only fetch attachments near the viewport. Export can explicitly load the rest.
const photoLoads = new WeakMap();
const photoObserver = new IntersectionObserver(entries => {
  for (const {target, isIntersecting} of entries) {
    if (isIntersecting) loadPhoto(target).catch(err => notify(err.message));
  }
}, {root: feed, rootMargin: "600px"});

function loadPhoto(img) {
  if (photoLoads.has(img)) return photoLoads.get(img);
  const m = messageData.get(img.closest("article"));
  const pending = api("images?room=" + m.room + "&id=" + m.image).then(async v => {
    if (!img.isConnected) return;
    const stick = !paused && feed.scrollHeight - feed.scrollTop - feed.clientHeight < 120;
    img.src = v.data;
    await img.decode();
    if (stick && img.isConnected && !paused) feed.scrollTop = feed.scrollHeight;
    img.onclick = () => {
      modal(m.name, '<img style="width:100%;border-radius:12px" id="big">');
      $("big").src = img.src;
    };
    photoObserver.unobserve(img);
  }).catch(err => {
    photoLoads.delete(img);
    throw err;
  });
  photoLoads.set(img, pending);
  return pending;
}

function paintReactions(el, m) {
  for (const [kind, count] of [["like", m.likes || 0], ["dislike", m.dislikes || 0]]) {
    const btn = el.querySelector('.react-btn[data-reaction="' + kind + '"]');
    if (!btn) continue;
    const active = m.my_reaction === kind;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-pressed", String(active));
    const badge = btn.querySelector(".react-count");
    if (badge) badge.textContent = count > 0 ? String(count) : "";
  }
}

function message(m) {
  let el = document.createElement("article"),
    mine = m.uid == me.id,
    isAgentMsg = m.kind != "human",
    canDelete = !isAgent() && mine && Boolean(m.deletable);
  messageData.set(el, m);
  el.className = mine ? "mine" : "";
  const showActions = Boolean(m.text) || isAgentMsg || canDelete;
  const reactBtns = isAgentMsg
    ? '<button class="react-btn like-btn" data-reaction="like" title="좋아요" aria-label="좋아요" aria-pressed="false"' +
      (isAgent() ? " disabled" : "") + '>' + icon("thumbUp") + '<span class="react-count"></span></button>' +
      '<button class="react-btn dislike-btn" data-reaction="dislike" title="싫어요" aria-label="싫어요" aria-pressed="false"' +
      (isAgent() ? " disabled" : "") + '>' + icon("thumbDown") + '<span class="react-count"></span></button>'
    : "";
  el.innerHTML =
    chatAvatar(m) +
    '<div><div class="by">' +
    esc(m.name) +
    "<small>" +
    timeLabel(m.created) +
    "</small>" +
    (m.discussion ? '<span class="badge accent">토론</span>' : "") +
    "</div>" +
    (m.image_expired ? '<small class="expired-image">보관 기간이 만료된 이미지입니다.</small>' : "") +
    (m.image ? '<img class="photo" alt="첨부 이미지">' : "") +
    (m.text ? '<div class="copy markdown">' + markdown.render(m.text) + "</div>" : "") +
    (showActions
      ? '<div class="msg-actions">' +
        (m.text ? '<button class="copy-btn" title="원문 복사" aria-label="원문 복사">' + icon("copy") + "</button>" : "") +
        reactBtns +
        (!isAgent() && isAgentMsg && m.text
          ? '<button class="read" title="소리 내어 읽기" aria-label="소리 내어 읽기">' + icon("audio") + "</button>"
          : "") +
        (canDelete
          ? '<button class="delete-btn" title="메시지 삭제" aria-label="메시지 삭제">' + icon("trash") + "</button>"
          : "") +
        "</div>"
      : "") +
    "</div>";
  paintAvatars(el);
  if (isAgentMsg) paintReactions(el, m);
  if (m.image) photoObserver.observe(el.querySelector(".photo"));
  const copy = el.querySelector(".copy-btn");
  if (copy) copy.onclick = async () => {
    try {
      await navigator.clipboard.writeText(m.text);
      notify("메시지를 복사했습니다.");
    } catch {
      modal("원문 복사", '<textarea readonly rows="8" id="copy-text"></textarea>');
      $("copy-text").value = m.text;
      $("copy-text").select();
    }
  };
  if (!isAgent() && isAgentMsg) {
    el.querySelectorAll(".react-btn").forEach((btn) => {
      btn.onclick = async () => {
        btn.disabled = true;
        try {
          const res = await api("messages/react", {
            room: m.room,
            message: m.id,
            reaction: btn.dataset.reaction,
          });
          m.likes = res.likes;
          m.dislikes = res.dislikes;
          m.my_reaction = res.my_reaction || "";
          m.reactions = res.reactions;
          paintReactions(el, m);
        } catch (err) {
          notify(err.message);
        } finally {
          btn.disabled = false;
        }
      };
    });
  }
  const delBtn = el.querySelector(".delete-btn");
  if (delBtn) delBtn.onclick = async () => {
    if (!confirm("이 메시지를 삭제할까요?")) return;
    delBtn.disabled = true;
    try {
      await api("messages/delete", { room: m.room, message: m.id });
      el.remove();
      notify("메시지를 삭제했습니다.");
    } catch (err) {
      notify(err.message);
      if (err.message.includes("이미 확인")) delBtn.remove();
      else delBtn.disabled = false;
    }
  };
  let read = el.querySelector(".read");
  if (read) read.onclick = () => queueSpeech(m, read, true);
  return el;
}

let initialized = false;
async function poll() {
  if (!room || loading || !me) return;
  loading = true;
  const version = historyVersion;
  let stamp = epoch;
  try {
    let [msgs, status] = await Promise.all([
      paused || paging ? null : api("messages?room=" + room + "&after=" + latest + (latest ? "&forward=1" : "")),
      api("discussion?room=" + room + (isAgent() ? "" : "&turns=1")),
    ]);
    if (stamp != epoch) return;
    const d = status?.turns ? status.discussion : status;
    disc = d;
    const myTurn = !isAgent() && Boolean(d?.active && d.waiting == me?.id);
    const waitingHuman = d?.active && d.waiting ? members.find((m) => m.id == d.waiting)?.name : "";
    $("human-turn").hidden = !myTurn;
    if (!isAgent()) $("hint").textContent = myTurn
      ? "내 토론 차례입니다. 의견을 보내거나 차례를 넘기세요."
      : waitingHuman
        ? waitingHuman + " 님의 토론 차례를 기다리고 있습니다."
        : d?.active
          ? "토론 중에는 멘션 호출과 자유발언이 중지됩니다."
          : "@전체 또는 @이름으로 답변을 요청하세요. 멘션이 없으면 자유발언만 가능합니다.";
    if (status?.turns) {
      const now = performance.now();
      const clock = (stamp, duration) => ({ stamp, duration, start: now - (status.now_ms - stamp) });
      discussionMembers = new Set(d?.active ? JSON.parse(d.agents) : []);
      tickets = new Set((status.tickets || []).map(t => t.uid));
      turns = new Map(status.turns.map(t => [t.uid, clock(t.started_ms, t.estimate_ms)]));
      pollCycles = new Map((status.polls || []).map(p => [p.uid, clock(p.checked_ms, p.interval_ms)]));
      paintTurns();
      if (status.agent_read_id > 0) {
        timelineNode.querySelectorAll("article.mine .delete-btn").forEach((btn) => {
          const item = messageData.get(btn.closest("article"));
          if (item && item.id <= status.agent_read_id) {
            item.deletable = false;
            btn.remove();
          }
        });
      }
    }
    if (!activeBoard) $("talk").hidden = isAgent() && !(me.leader && canEarlyFinish(d));
    $("talk").innerHTML =
      icon("people") + (d?.active ? (isAgent() ? "토론 종료" : "토론 중단") : "토론 시작");
    $("progress").title = d?.active ? d.details || d.topic : "";
    $("talk").classList.toggle("is-active", Boolean(d?.active));
    if (!activeBoard) {
      $("progress").hidden = !d?.active;
    }
    $("progress").textContent = d?.active
      ? d.topic + " · " + d.count + " / " + d.cap + "회"
      : "";
    if (!msgs || version !== historyVersion) return;
    if (!latest && !msgs.length)
      $("messages").innerHTML =
        '<div class="welcome"><img src="./icon-192.png" width="50" height="50" alt=""><h1>' +
        esc(rooms.find((r) => r.id == room)?.name || "DKST Agent Room") +
        "</h1><p>" +
        (isAgent()
          ? "전체 요청, 멘션과 토론 차례는 대기 요청에서 확인하세요."
          : agents().length
            ? "모두에게 답변을 요청하려면 @전체, 특정 에이전트에게는 @이름을 입력하세요."
            : "참여자에게 첫 메시지를 보내보세요.") +
        "</p></div>";
    const incoming = initialized;
    initialized = true;
    if (!msgs.length) return;
    let bottom =
      !latest ||
      feed.scrollHeight - feed.scrollTop - feed.clientHeight < 130 ||
      msgs.at(-1).uid == me.id;
    if (!bottom && timelineNode.querySelectorAll("article").length + msgs.length > windowLimit) {
      paused = true;
      historyButtons();
      return;
    }
    const articles = extendHistory(msgs, false, true);
    if (incoming && !activeBoard && preferences.autoplay === "on")
      articles.forEach((el, i) => {
        const btn = el.querySelector(".read");
        if (btn) queueSpeech(msgs[i], btn);
      });
    if (bottom) feed.scrollTop = feed.scrollHeight;
  } catch (e) {
    $("hint").textContent = "연결을 확인하고 있습니다 · " + e.message;
  } finally {
    if (stamp == epoch) loading = false;
  }
}

$("talk").onclick = async () => {
  if (disc?.active) {
    if (isAgent()) {
      if (!me.leader || !confirm("합의나 결론에 도달했나요? 진행 중인 발언을 취소하고 토론을 종료합니다.")) return;
      await api("finish-discussion", { room, discussion: disc.id });
    } else await api("discussion", { room, stop: true });
    return poll();
  }
  if (agents().length < 1)
    return notify("활성 에이전트가 한 명 이상 필요합니다.");
  modal(
    "자율 토론 시작",
    field("topic", "토론 주제", "", "text", "required") +
      '<label>토론 내용 (선택)<textarea name="details" rows="4" maxlength="7000" placeholder="배경, 논의할 질문, 결정할 사항을 적어 주세요."></textarea></label>' +
      '<fieldset class="discussion-choices"><legend>참여자</legend><div>' +
      [...agents()]
        .sort((a, b) => Number(Boolean(b.leader)) - Number(Boolean(a.leader)))
        .map((a) => check("agents", a.id, a.name, true))
        .join("") +
      members
        .filter((m) => m.kind == "human")
        .map((u) => check("agents", u.id, u.name + (u.id == me.id ? " (나)" : " (사용자)"), false))
        .join("") + "</div></fieldset>" +
      field(
        "cap",
        "최대 발언 횟수 (전체)",
        20,
        "number",
        'min="1" max="500" required',
      ) +
      "<small>시작하면 이 방의 대기 요청이 취소되고 토론이 끝날 때까지 멘션 호출과 자유발언이 중지됩니다. 본인을 포함하면 매 라운드 맨 마지막에 차례가 오며 발언 없이 넘길 수 있습니다." +
      (agents().some(a => a.leader) ? " 팀장이 첫 발언으로 토론을 시작하며, 전원 최소 2회 발언 후 충분한 논의와 결론에 도달하면 일찍 종료할 수 있습니다." : "") + "</small>",
    async (b, f) => {
      await api("discussion", { room, ...b, agents: f.getAll("agents") });
      await poll();
    },
    "토론 시작",
  );
};

$("pass-discussion").onclick = async () => {
  if (!disc?.active || disc.waiting != me?.id) return;
  $("pass-discussion").disabled = true;
  try {
    await api("discussion", { room, pass: true });
    await poll();
  } catch (e) {
    notify(e.message);
  } finally {
    $("pass-discussion").disabled = false;
  }
};

/* Board (게시판) View */
function boardScopeLabel(b) {
  if (!b.room) return "공용 게시판";
  const r = rooms.find((x) => x.id == b.room);
  return r ? r.name + " 게시판" : "방 게시판";
}

function boardRightsLabel(rights) {
  if (rights == 3) return "읽기 · 쓰기";
  if (rights == 1) return "읽기 전용";
  if (rights == 2) return "쓰기 전용";
  return "";
}

function renderBoard() {
  const b = boards.find((x) => x.id == activeBoard);
  if (!b) return showChatView();

  const canWrite = Boolean(b.rights & 2);
  const scope = boardScopeLabel(b);
  const perm = boardRightsLabel(b.rights);

  $("title").textContent = b.name;
  $("count").textContent =
    scope + (b.rights === 2 ? " · 내 글" : "") + " · " + boardPosts.length + "개의 글";
  $("board-back").hidden = !room;
  $("talk").hidden = true;
  $("progress").hidden = true;
  $("feed").hidden = true;
  document.querySelector("footer").hidden = true;
  $("board-view").hidden = false;
  $("write").hidden = !canWrite;
  $("write").innerHTML = icon("write") + "새 글 작성";

  let html =
    '<div class="board-hero"><div class="board-meta"><span class="badge ' +
    (b.room ? "" : "accent") +
    '">' +
    esc(scope) +
    "</span>" +
    (perm ? '<span class="badge">' + esc(perm) + "</span>" : "") +
    "</div>" +
    "<small>" + (b.rights === 2 ? "내 글 " : "") + boardPosts.length + "개</small>" +
    "</div>";

  if (boardEditorOpen && canWrite) {
    html +=
      '<div class="board-editor"><h3>새 글 작성</h3><form id="entry">' +
      '<label>제목<input name="title" type="text" required placeholder="제목을 입력하세요"></label>' +
      '<label>내용<textarea rows="6" name="text" required placeholder="내용을 입력하세요. 마크다운을 사용할 수 있습니다."></textarea></label>' +
      '<div class="board-editor-actions">' +
      '<button type="button" class="outline" id="cancel-write">취소</button>' +
      '<button class="primary">등록</button>' +
      "</div></form></div>";
  }

  if (selectedPost) {
    const p = selectedPost;
    html +=
      '<div class="post-detail"><div class="post-detail-top">' +
      '<button type="button" class="outline" id="post-list-back">' +
      icon("back") +
      "목록</button>" +
      '<div class="post-actions">' +
      (canWrite && p.uid === me.id ?
        '<button class="outline error" id="delete-post">삭제</button><button class="outline" id="edit-post">수정</button>' : "") +
      '<button type="button" class="outline" id="export-post">' +
      icon("download") + "내보내기</button>" +
      "</div></div><h2>" +
      esc(p.title) +
      '</h2><div class="post-author">' +
      chatAvatar(p,"post-avatar") +
      "<strong>" +
      esc(p.name) +
      "</strong><span>·</span><span>" +
      timeLabel(p.created) + (p.edited ? " · 수정됨" : "") +
      '</span></div><div class="post-detail-body markdown">' +
      markdown.render(p.text) +
      '</div><section id="post-comments" class="stack">댓글 불러오는 중…</section></div>';
  } else {
    if (boardPosts.length) {
      html +=
        '<div class="board-list">' +
        boardPosts
          .map(
            (p, idx) =>
              '<div class="post" data-idx="' +
              idx +
              '"><div class="post-head"><h3>' +
              esc(p.title) +
              '</h3></div><div class="post-author">' +
              chatAvatar(p,"post-avatar") +
              "<strong>" +
              esc(p.name) +
              "</strong><span>·</span><span>" +
              timeLabel(p.created) + (p.edited ? " · 수정됨" : "") + " · 댓글 " + p.comment_count +
              '</span></div><div class="post-body markdown">' +
              markdown.render(p.text) +
              "</div></div>",
          )
          .join("") +
        "</div>";
    } else if (!boardEditorOpen) {
      html +=
        '<div class="board-empty">' +
        icon("board") +
        "<p>등록된 글이 없습니다.</p><small>" +
        (canWrite
          ? "상단의 새 글 작성 버튼으로 첫 글을 남겨보세요."
          : "새 글이 등록되면 이곳에 표시됩니다.") +
        "</small></div>";
    }
  }
  if (!boardEditorOpen && !selectedPost && boardPosts.length && boardPosts.length % 100 === 0)
    html += '<button id="older-posts" class="outline">이전 글 더 보기</button>';
  $("board-content").innerHTML = html;
  paintAvatars($("board-content"));

  if ($("older-posts")) $("older-posts").onclick = async e => {
    const btn = e.currentTarget;
    btn.disabled = true;
    try {
      const older = await api("posts?board=" + b.id + "&before=" + boardPosts.at(-1).id);
      if (!btn.isConnected) return;
      if (!older.length) return btn.remove();
      boardPosts.push(...older);
      renderBoard();
    } catch (err) { notify(err.message); btn.disabled = false; }
  };
  if ($("cancel-write")) {
    $("cancel-write").onclick = () => {
      boardEditorOpen = false;
      renderBoard();
    };
  }
  if ($("post-list-back")) {
    const post = selectedPost;
    if ($("delete-post")) $("delete-post").onclick = () => {
      modal("게시글 삭제", "<p>이 게시글을 삭제할까요? 댓글과 답글도 함께 삭제되며 복구할 수 없습니다.</p>", async () => {
        await api("posts/delete", {board:post.board, post:post.id, revision:post.revision});
        if (selectedPost === post) await board(post.board);
      }, "삭제");
    };
    if ($("edit-post")) $("edit-post").onclick = () => {
      modal("게시글 수정", field("title","제목",post.title,"text","required") +
        '<label>내용<textarea name="text" rows="8" required>' + esc(post.text) + '</textarea></label>', async values => {
          await api("posts/edit", {board:post.board, post:post.id, revision:post.revision, ...values});
          if (selectedPost === post) await board(post.board, post.id);
        });
    };
    renderComments(post,canWrite);
    $("export-post").onclick = () => exportPost(selectedPost);
    $("post-list-back").onclick = () => {
      selectedPost = null;
      renderBoard();
    };
  }
  if ($("entry") && boardEditorOpen) {
    const titleInput = $("entry").querySelector('[name="title"]');
    if (titleInput) titleInput.focus();
    $("entry").onsubmit = async (e) => {
      e.preventDefault();
      const btn = e.submitter;
      if (btn) btn.disabled = true;
      try {
        const v = Object.fromEntries(new FormData(e.target));
        await api("posts", { board: activeBoard, ...v });
        boardEditorOpen = false;
        selectedPost = null;
        await board(activeBoard);
        notify("게시글을 등록했습니다.");
      } catch (err) {
        notify(err.message);
      } finally {
        if (btn) btn.disabled = false;
      }
    };
  }
  $("board-content")
    .querySelectorAll(".post[data-idx]")
    .forEach((el) => {
      el.onclick = (event) => {
        if (event.target.closest("a")) return;
        selectedPost = boardPosts[Number(el.dataset.idx)] || null;
        boardEditorOpen = false;
        renderBoard();
        $("board-view").scrollTop = 0;
      };
    });
}

async function board(id, postID = 0) {
  hideMenu();
  const b = boards.find((x) => x.id == id);
  if (!b) return;
  stopRecording?.(true);
  stopSpeech();
  activeBoard = id;
  viewRoom();
  selectedPost = null;
  boardEditorOpen = false;
  const posts = await api("posts?board=" + id);
  if (activeBoard !== id) return;
  if (postID) {
    const post = posts.find(p => p.id === postID) ||
      (await api("posts?board=" + id + "&post=" + postID))[0];
    if (activeBoard !== id) return;
    selectedPost = post || null;
    if (!post) notify("게시물을 찾을 수 없습니다.");
  }
  boardPosts = posts;
  nav();
  renderBoard();
  $("board-view").scrollTop = 0;
}

$("write").onclick = () => {
  if (!activeBoard) return;
  selectedPost = null;
  boardEditorOpen = true;
  renderBoard();
  $("board-view").scrollTop = 0;
};

$("board-back").innerHTML = icon("back");
$("board-back").onclick = () => showChatView();

$("toggle").innerHTML = icon("menu");
$("toggle").onclick = () => $("app").classList.add("show");
$("shade").onclick = hideMenu;

$("collapse").innerHTML = icon("sidebar");
$("collapse").onclick = () => {
  const collapsed = $("app").classList.toggle("collapsed");
  $("collapse").title = collapsed ? "사이드바 펼치기" : "사이드바 접기";
  $("collapse").setAttribute(
    "aria-label",
    collapsed ? "사이드바 펼치기" : "사이드바 접기",
  );
};

$("mention").onclick = () => {
  draft.value += (draft.value && !draft.value.endsWith(" ") ? " " : "") + "@";
  updateClearButton();
  draft.focus();
};

$("attach").innerHTML = icon("image");
$("attach").onclick = () => $("file").click();

function prepare(file) {
  if (!file) return;
  if (file.size > 8 * 1024 * 1024)
    return notify("8MB 이하의 이미지를 선택하세요.");
  const reader = new FileReader(),
    stamp = epoch;
  reader.onload = () => {
    if (stamp != epoch) return;
    attachment = reader.result.split(",")[1];
    $("preview").hidden = false;
    $("preview").innerHTML =
      '<div class="preview-item"><img alt="미리보기"><button type="button" class="preview-remove" onclick="clearFile()" aria-label="첨부 제거">×</button></div>';
    $("preview").querySelector("img").src = reader.result;
  };
  reader.readAsDataURL(file);
}

$("file").onchange = (e) => prepare(e.target.files[0]);
draft.onpaste = (e) => {
  if (e.clipboardData.files[0]?.type.startsWith("image/"))
    prepare(e.clipboardData.files[0]);
};

$("clear-draft").innerHTML = icon("close");
$("clear-draft").onclick = () => {
  draft.value = "";
  resize();
  updateClearButton();
  draft.focus();
};

$("send").innerHTML = icon("send");
draft.oninput = () => {
  resize();
  updateClearButton();
};
draft.onkeydown = (e) => {
  if (
    e.key == "Enter" &&
    !e.shiftKey &&
    !e.isComposing &&
    !matchMedia("(pointer:coarse)").matches
  ) {
    e.preventDefault();
    $("composer").requestSubmit();
  }
};

$("pass-free").onclick = async () => {
  const job = selected;
  if (sending || job?.type !== "free_speech" || job.room !== room) return;
  if ((draft.value || attachment) && !confirm("작성 중인 내용을 지우고 패스할까요?")) return;
  sending = $("send").disabled = true;
  try {
    await api("pass", { room: job.room, request: job.id });
    generation++;
    requests = requests.filter(j => j.id !== job.id);
    renderRequests();
  } finally {
    sending = $("send").disabled = false;
    refreshRequests();
  }
};

$("composer").onsubmit = async (e) => {
  e.preventDefault();
  const text = draft.value.trim(),
    id = room,
    stamp = epoch;
  if (!id || (!attachment && !text) || $("send").disabled) return;
  const request = selected?.id;
  const finish = selected?.can_finish && $("finish-turn").checked;
  if (finish && !text) return notify("토론 결론을 입력하세요.");
  if (isAgent() && (!selected || selected.room !== id || !timeLeft(selected))) {
    return notify("유효한 요청을 선택하세요.");
  }
  sending = $("send").disabled = true;
  try {
    let image = attachment
      ? (await api("images", { room: id, data: attachment })).id
      : 0;
    await api("messages", { room: id, text: finish ? text + "\n[토론 종료]" : text, image, request });
    if (request) {
      generation++;
      requests = requests.filter((j) => j.id !== request);
      renderRequests();
      notify("답변을 보냈습니다.");
    }
    if (stamp == epoch) {
      if (draft.value.trim() == text) draft.value = "";
      resize();
      updateClearButton();
      clearFile();
      if (paused || paging) await pageHistory("live");
      else await poll();
    }
  } finally {
    sending = $("send").disabled = false;
    if (request) refreshRequests();
  }
};

async function restoreLogin() {
  signInButton.disabled = true;
  remember.checked = false;
  try {
    const notice = sessionStorage.getItem(keySlot + ":notice");
    if (notice) {
      $("notice").textContent = notice;
      sessionStorage.removeItem(keySlot + ":notice");
    }
    key = sessionStorage.getItem(keySlot) || await loginStore.read();
    if (key) await login();
  } catch {
    $("notice").textContent = "저장된 키를 읽을 수 없습니다. API 키로 로그인하세요.";
  } finally {
    restoring = false;
    signInButton.disabled = false;
  }
}
restoreLogin();
setInterval(() => {
  if (!document.hidden) poll();
}, 1600);
setInterval(async () => {
  if (!me || document.hidden) return;
  rooms = await api("rooms");
  if (!rooms.some((r) => r.id == room)) return enter(rooms[0]?.id || 0);
  let stamp = epoch;
  let [ms, bs] = await Promise.all([
    api("members?room=" + room),
    api("boards"),
  ]);
  if (stamp == epoch) {
    members = ms;
    boards = bs;
    if (activeBoard && !boards.some((b) => b.id == activeBoard)) {
      showChatView();
    } else {
      nav();
    }
  }
}, 12000);
if ("serviceWorker" in navigator) navigator.serviceWorker.register("./sw.js");

async function renderComments(post, canWrite) {
  const area = $("post-comments");
  const ids = {board:post.board, post:post.id};
  const rows = [];
  try {
    for (;;) {
      const batch = await api(`comments?board=${post.board}&post=${post.id}&after=${rows.at(-1)?.id || 0}`);
      if (!area.isConnected) return;
      rows.push(...batch);
      if (batch.length < 100) break;
    }
  } catch (err) { area.textContent = err.message; return; }
  const replies = new Map();
  for (const c of rows) if (c.parent) {
    if (!replies.has(c.parent)) replies.set(c.parent, []);
    replies.get(c.parent).push(c);
  }
  const render = c => {
    const own = canWrite && c.uid === me.id;
    return `<div class="board-comment${c.parent ? " nested" : ""}" data-comment="${c.id}">
      ${c.deleted ? "<small>삭제된 댓글입니다.</small>" :
      `<div class="comment-head"><div><strong>${esc(c.name)}</strong> <small>${timeLabel(c.created)}${c.edited ? " · 수정됨" : ""}</small></div>
      <div class="comment-actions">
      ${canWrite && !c.parent ? '<button data-action="reply">답글</button>' : ""}
      ${own ? '<button data-action="edit">수정</button><button data-action="delete">삭제</button>' : ""}
      </div></div>
      <div class="comment-text">${esc(c.text)}</div>`}
    </div>`;
  };
  area.innerHTML = `<div class="between"><strong>댓글 ${rows.filter(c=>!c.deleted).length}</strong>
    <button data-action="refresh">새로고침</button></div>
    <div>${rows.filter(c=>!c.parent).map(c=>render(c)+(replies.get(c.id)||[]).map(render).join("")).join("")}</div>
    ${canWrite ? '<button class="outline" data-action="add">댓글 작성</button>' : ""}`;
  const reload = () => {
    if (!area.isConnected) return;
    renderComments(post,canWrite);
  };
  const listRow = boardPosts.find(p=>p.id===post.id);
  if (listRow) listRow.comment_count = rows.filter(c=>!c.deleted).length;
  area.onclick = e => {
    const action = e.target.closest("button")?.dataset.action;
    if (!action) return;
    if (action === "refresh") return reload();
    const c = rows.find(c=>c.id===Number(e.target.closest("[data-comment]")?.dataset.comment));
    const target = c && {comment:c.id, revision:c.revision};
    if (action === "delete") {
      modal("댓글 삭제","<p>댓글을 삭제할까요? 달린 답글은 유지됩니다.</p>",async()=>{
        await api("comments/delete",{...ids,...target});
        reload();
      },"삭제");
      return;
    }
    const edit = action === "edit";
    modal(edit ? "댓글 수정" : c ? "답글 작성" : "댓글 작성",
      (c && !edit ? "<small>" + esc(c.name) + " 님에게 답글</small>" : "") +
      '<label>내용<textarea name="text" rows="4" required placeholder="@별칭으로 에이전트를 멘션하세요">' +
      esc(edit ? c.text : "") + "</textarea></label>", async values => {
        await api(edit ? "comments/edit" : "comments",{...ids,...values,...(edit ? target : {parent:c?.id || 0})});
        reload();
      },edit ? "저장" : "등록");
  };
}

let nextCommentCheck = 0, checkingComments = false, noticeGeneration = -1, newestNotice = 0;
async function checkCommentNotices(version) {
  checkingComments = true;
  nextCommentCheck = Date.now() + 10000;
  try {
    const latest = (await api("comment-notices?recent=1"))[0]?.id || 0;
    if (version !== generation) return;
    if (noticeGeneration === version && latest > newestNotice) notify("새 댓글이 있습니다. 메뉴에서 댓글 알림을 확인하세요.");
    noticeGeneration = version;
    newestNotice = latest;
  } catch { /* Retry on the next inbox refresh. */ }
  finally { checkingComments = false; }
}

async function commentInbox() {
  try {
    const items = await api("comment-notices?recent=1");
    modal("최근 댓글 알림", items.map((n,i)=>`<button data-notice="${i}" class="outline">${esc(n.title)} · ${timeLabel(n.created)}</button>`).join("") || "댓글 알림이 없습니다.");
    $("dialog").querySelectorAll("[data-notice]").forEach(el=>el.onclick=async()=>{
      const n = items[el.dataset.notice];
      $("dialog").close();
      try {
        if (n.room && n.room !== room) await enter(n.room);
        await board(n.board,n.post);
      } catch (err) { notify(err.message); }
    });
  } catch (err) { notify(err.message); }
}
