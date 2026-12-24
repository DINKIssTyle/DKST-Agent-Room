// A browser subscription belongs to this installation and one account at a time.
const pushSlot = "dkst-push:" + new URL(".", document.baseURI).pathname;
function defaultDeviceName() {
  const ua = navigator.userAgent;
  const os =
    /iPad|iPhone|Android|Windows|Macintosh|Linux/.exec(ua)?.[0] || "PWA";
  const browser = /Edg\//.test(ua)
    ? "Edge"
    : /Firefox|FxiOS/.test(ua)
      ? "Firefox"
      : /Chrome|CriOS/.test(ua)
        ? "Chrome"
        : /Safari/.test(ua)
          ? "Safari"
          : "";
  return [os, browser].filter(Boolean).join(" ");
}
let pushLabel,
  pushDevice,
  pushEnabled = false,
  pushChat = false,
  pushForeground = false,
  pushKey;
const pushSupported =
  "serviceWorker" in navigator &&
  "PushManager" in window &&
  "Notification" in window &&
  window.isSecureContext;

function pushAPI(action, extra = {}) {
  return api("push", { device: pushDevice, action, ...extra });
}

function viewRoom() {
  if (!pushEnabled || !pushChat || pushForeground) return;
  const viewing =
    document.hasFocus() && !document.hidden && !activeBoard ? room : 0;
  pushAPI("view", { room: viewing }).catch(() => {});
}
window.addEventListener("focus", viewRoom);
window.addEventListener("blur", viewRoom);
document.addEventListener("visibilitychange", viewRoom);
setInterval(viewRoom, 6000);

async function loadPush() {
  if (!pushSupported || isAgent()) return;
  pushDevice = localStorage.getItem(pushSlot) || crypto.randomUUID();
  localStorage.setItem(pushSlot, pushDevice);
  const status = await pushAPI("status");
  pushKey = status.public;
  pushLabel = status.settings?.label || defaultDeviceName();
  pushEnabled = !!status.settings && Notification.permission === "granted";
  pushChat = !!status.settings?.chat;
  pushForeground = !!status.settings?.foreground;
  if (pushEnabled) {
    const reg = await navigator.serviceWorker.ready;
    const sub = await reg.pushManager.getSubscription();
    if (!sub) pushEnabled = false;
  }
  if (!pushEnabled && status.settings) await pushAPI("off");
  viewRoom();
  return pushEnabled ? status.settings : null;
}

async function disablePush() {
  if (!pushDevice || !pushEnabled) return;
  await pushAPI("off");
  pushEnabled = false;
  const reg = await navigator.serviceWorker.getRegistration();
  const sub = await reg?.pushManager.getSubscription();
  if (sub) await sub.unsubscribe();
}

async function notificationSettings() {
  if (!pushSupported || location.protocol !== "https:") {
    return modal(
      "새 메시지 알림",
      "<p>HTTPS와 웹 푸시를 지원하는 브라우저가 필요합니다. iPhone과 iPad에서는 홈 화면에 추가한 앱을 열어 주세요.</p>",
    );
  }
  const settings = await loadPush();
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const selected = JSON.parse(settings?.board_ids || "[]");
  const readable = boards.filter(b => b.rights & 1);
  const mode = settings?.board_mode || "off";
  if (Notification.permission === "denied")
    return modal(
      "새 메시지 알림",
      "<p>알림이 차단되었습니다. 브라우저 또는 기기 설정에서 이 사이트의 알림을 허용해 주세요.</p>",
    );
  modal(
    "새 메시지 알림",
    check("enable", "1", "이 기기에서 에이전트 답변 알림 받기", !!settings?.chat) +
      check(
        "foreground",
        "1",
        "현재 보고 있는 채팅방도 알림 받기",
        pushForeground,
      ) +
      check("posts", "1", "게시판 새 글 알림 받기", mode !== "off") +
      '<div id="push-boards" class="stack">' +
      select("boardMode", "알림 받을 게시판", { all: "전체 게시판", selected: "게시판별 선택" }, mode) +
      '<div id="push-selection" class="stack">' +
      (readable.map(b => check("boardId", b.id, b.name + " · " + boardScopeLabel(b), selected.includes(b.id))).join("") ||
        "<small>읽을 수 있는 게시판이 없습니다.</small>") +
      "</div></div>" +
      select("schedule", "알림 수신 시간", { always: "24시간", range: "시간 지정" }, settings?.start_time ? "range" : "always") +
      '<div id="push-hours" class="stack"><div class="push-times">' +
      field("start", "시작", settings?.start_time || "09:00", "time", "required") +
      field("end", "종료", settings?.end_time || "22:00", "time", "required") +
      "</div><small>" + esc(zone) + " 기준으로 채팅과 게시판에 함께 적용합니다. 시간 밖에 발생한 알림은 건너뜁니다.</small></div>" +
      field(
        "label",
        "기기 이름",
        pushLabel,
        "text",
        'maxlength="48" required',
      ) +
      "<small>이 기기에서 로그아웃하면 알림이 꺼집니다.</small>",
    async (values, form) => {
      if (!values.enable && !values.posts) {
        await disablePush();
        notify("알림을 껐습니다.");
        return;
      }
      const boardMode = values.posts ? values.boardMode : "off";
      const ids = form.getAll("boardId").map(Number);
      const timed = values.schedule === "range";
      if (boardMode === "selected" && !ids.length) throw Error("게시판을 하나 이상 선택하세요.");
      if (timed && values.start === values.end) throw Error("시작과 종료 시각을 다르게 지정하세요.");
      if ((await Notification.requestPermission()) !== "granted")
        throw Error("알림 권한을 허용해 주세요.");
      const reg = await navigator.serviceWorker.ready;
      const bytes = Uint8Array.from(
        atob(
          pushKey.replace(/-/g, "+").replace(/_/g, "/") +
            "=".repeat((4 - (pushKey.length % 4)) % 4),
        ),
        (c) => c.charCodeAt(0),
      );
      let sub = await reg.pushManager.getSubscription();
      if (
        sub &&
        String(new Uint8Array(sub.options.applicationServerKey)) !==
          String(bytes)
      ) {
        await sub.unsubscribe();
        sub = null;
      }
      sub ??= await reg.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: bytes,
      });
      const { endpoint, keys } = sub.toJSON();
      await pushAPI("on", {
        label: values.label.trim() || defaultDeviceName(),
        origin: location.origin,
        endpoint,
        ...keys,
        chat: !!values.enable,
        board_mode: boardMode,
        board_ids: ids,
        start_time: timed ? values.start : "",
        end_time: timed ? values.end : "",
        zone,
        foreground: !!values.foreground,
      });
      pushEnabled = true;
      pushChat = !!values.enable;
      pushForeground = !!values.foreground;
      viewRoom();
      notify("이 기기에서 알림을 받습니다.");
    },
  );
  const f = $("dialog").querySelector("form");
  const { enable, foreground, posts, boardMode, schedule, start, end, label } = f.elements;
  f.onchange = () => {
    foreground.disabled = !enable.checked;
    label.disabled = schedule.disabled = !enable.checked && !posts.checked;
    $("push-boards").hidden = !posts.checked;
    $("push-selection").hidden = boardMode.value !== "selected";
    $("push-hours").hidden = start.disabled = end.disabled = schedule.disabled || schedule.value !== "range";
  };
  f.onchange();
}

async function openPushPost(id, post) {
  const target = boards.find(b => b.id === id && (b.rights & 1));
  if (!target) return notify("게시판에 접근할 수 없습니다.");
  if (target.room && target.room !== room) await enter(target.room);
  await board(id, post);
}

async function openInitialPost() {
  const url = new URL(location.href);
  const id = Number(url.searchParams.get("board"));
  if (!id) return;
  const post = Number(url.searchParams.get("post"));
  url.searchParams.delete("board");
  url.searchParams.delete("post");
  history.replaceState(null, "", url);
  await openPushPost(id, post);
}

function notificationRoom() {
  const target = Number(new URL(location.href).searchParams.get("room"));
  return rooms.find((r) => r.id === target)?.id || rooms[0]?.id || 0;
}
if ("serviceWorker" in navigator)
  navigator.serviceWorker.addEventListener("message", (e) => {
    if (e.data?.type !== "open-room") return;
    const target = e.data.room;
    if (me && e.data.board) {
      if ((boardEditorOpen || draft.value || attachment) &&
          !confirm("작성 중인 내용이 사라질 수 있습니다. 알림이 온 게시물로 이동할까요?")) return;
      boardEditorOpen = false;
      openPushPost(e.data.board, e.data.post).catch(err => notify(err.message));
    } else if (me && rooms.some((r) => r.id === target)) {
      if (room === target && !activeBoard) return hideMenu();
      if (
        (draft.value || attachment) &&
        !confirm("작성 중인 메시지를 지우고 알림이 온 방으로 이동할까요?")
      )
        return;
      enter(target);
    } else if (!me) {
      const url = new URL(location.href);
      url.searchParams.set("room", target);
      if (e.data.board) {
        url.searchParams.set("board", e.data.board);
        url.searchParams.set("post", e.data.post);
      }
      history.replaceState(null, "", url);
    }
  });
