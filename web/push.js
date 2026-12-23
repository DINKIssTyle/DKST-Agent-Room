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
  if (!pushEnabled || pushForeground) return;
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
  pushForeground = !!status.settings?.foreground;
  if (pushEnabled) {
    const reg = await navigator.serviceWorker.ready;
    const sub = await reg.pushManager.getSubscription();
    if (!sub) pushEnabled = false;
  }
  if (!pushEnabled && status.settings) await pushAPI("off");
  viewRoom();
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
  await loadPush();
  if (Notification.permission === "denied")
    return modal(
      "새 메시지 알림",
      "<p>알림이 차단되었습니다. 브라우저 또는 기기 설정에서 이 사이트의 알림을 허용해 주세요.</p>",
    );
  modal(
    "새 메시지 알림",
    check("enable", "1", "이 기기에서 에이전트 답변 알림 받기", pushEnabled) +
      check(
        "foreground",
        "1",
        "현재 보고 있는 채팅방도 알림 받기",
        pushForeground,
      ) +
      field(
        "label",
        "기기 이름",
        pushLabel,
        "text",
        'maxlength="48" required',
      ) +
      "<small>참여한 방에서 에이전트가 답하면 방 이름과 에이전트 이름을 표시합니다. 이 기기에서 로그아웃하면 알림이 꺼집니다.</small>",
    async (values) => {
      if (!values.enable) {
        await disablePush();
        notify("알림을 껐습니다.");
        return;
      }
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
        foreground: !!values.foreground,
      });
      pushEnabled = true;
      pushForeground = !!values.foreground;
      viewRoom();
      notify("이 기기에서 알림을 받습니다.");
    },
  );
  const { enable, foreground, label } = $("entry").elements;
  enable.onchange = () => {
    label.disabled = foreground.disabled = !enable.checked;
  };
  enable.onchange();
}

function notificationRoom() {
  const target = Number(new URL(location.href).searchParams.get("room"));
  return rooms.find((r) => r.id === target)?.id || rooms[0]?.id || 0;
}
if ("serviceWorker" in navigator)
  navigator.serviceWorker.addEventListener("message", (e) => {
    if (e.data?.type !== "open-room") return;
    const target = e.data.room;
    if (me && rooms.some((r) => r.id === target)) {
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
      history.replaceState(null, "", url);
    }
  });
