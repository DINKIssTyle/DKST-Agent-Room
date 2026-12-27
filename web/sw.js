const scopeURL = self.registration.scope;
const cacheName = "dkst-room-shell-v36:" + scopeURL;
self.addEventListener("install", (e) =>
  e.waitUntil(
    caches
      .open(cacheName)
      .then((c) =>
        c.addAll([
          "./",
          "./icon-32.png",
          "./icon-180.png",
          "./icon-192.png",
          "./icon-192.png?v=2",
          "./icon-512.png?v=2",
          "./site.webmanifest",
          "./base.css",
          "./chat.css",
          "./vendor/markdown-it.min.js",
          "./vendor/html2canvas-pro.min.js",
          "./preferences.js",
          "./speech.js",
          "./history.js",
          "./chat.js",
          "./push.js",
          "./remember.js",
          "./ui.js",
        ]),
      ),
  ),
);
self.addEventListener("fetch", (e) => {
  const u = new URL(e.request.url);
  if (
    !u.href.startsWith(scopeURL) ||
    u.href.startsWith(scopeURL + "api/") ||
    e.request.method != "GET"
  )
    return;
  e.respondWith(
    fetch(e.request).catch(() => caches.match(e.request, { cacheName })),
  );
});

self.addEventListener("activate", (e) => {
  e.waitUntil(caches.delete("dkst-room-shell-v35:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v34:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v33:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v32:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v31:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v30:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v29:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v28:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v27:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v26:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v25:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v24:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v15:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v14:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v13:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v12:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v11:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v10:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v7:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v9:" + scopeURL));
  e.waitUntil(caches.delete("dkst-room-shell-v8:" + scopeURL));
  if (new URL(scopeURL).pathname === "/")
    e.waitUntil(
      Promise.all(
        ["v1", "v2"].map((v) => caches.delete("dkst-room-shell-" + v)),
      ),
    );
});

self.addEventListener("push", (event) => {
  const data = event.data.json();
  // Push services can hold an accepted notification while a device is offline.
  if (data.start_time) {
    const clock = new Intl.DateTimeFormat("en-GB", {
      timeZone: data.zone, hour: "2-digit", minute: "2-digit", hourCycle: "h23",
    }).format(new Date());
    const { start_time: start, end_time: end } = data;
    if (start < end ? clock < start || clock >= end : clock < start && clock >= end) return;
  }
  event.waitUntil(
    self.registration.showNotification(data.title, {
      body: data.post ? "새 게시물이 등록되었습니다." : data.agent + " 에이전트가 새 메시지를 보냈습니다.",
      icon: new URL("icon-192.png", scopeURL).href,
      tag: scopeURL + (data.post ? "post-" + data.post : "message-" + data.message),
      data: { room: data.room, board: data.board, post: data.post },
    }),
  );
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const { room, board, post } = event.notification.data;
  event.waitUntil(
    (async () => {
      const url = new URL(scopeURL);
      const windows = await self.clients.matchAll({
        type: "window",
        includeUncontrolled: true,
      });
      const tab = windows.find((c) => new URL(c.url).pathname === url.pathname);
      if (tab) {
        await tab.focus();
        tab.postMessage({ type: "open-room", room, board, post });
      } else {
        url.searchParams.set("room", room);
        if (board) {
          url.searchParams.set("board", board);
          url.searchParams.set("post", post);
        }
        await self.clients.openWindow(url.href);
      }
    })(),
  );
});
