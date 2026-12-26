const $ = (id) => document.getElementById(id);
const esc = (v) =>
  String(v ?? "").replace(
    /[&<>"']/g,
    (c) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        c
      ],
  );
const systemDark = matchMedia("(prefers-color-scheme: dark)");
function applyTheme(theme = "auto") {
  const dark = theme === "dark" || (theme === "auto" && systemDark.matches);
  document.documentElement.classList.toggle("dark", dark);
  document.querySelectorAll('meta[name="theme-color"]').forEach(meta => {
    meta.media = meta.content === (dark ? "#131314" : "#ffffff") ? "all" : "not all";
  });
  systemDark.onchange = () => applyTheme(theme);
}
applyTheme();

const icons = {
  search: "M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0m-2 5 6 6",
  settings: "M4 7h5m4 0h7M4 17h9m4 0h3M9 5h4v4H9zM13 15h4v4h-4z",
  download: "M12 3v12m-5-5 5 5 5-5M4 16v5h16v-5",
  copy: "M9 9h11v12H9zM15 6V3H4v12h2",
  bell: "M18 9a6 6 0 0 0-12 0c0 6-3 6-3 8h18c0-2-3-2-3-8M10 20a2 2 0 0 0 4 0",
  people:
    "M15 21v-2a5 5 0 0 0-5-5H7a5 5 0 0 0-5 5v2M12 7a3.5 3.5 0 1 1-7 0 3.5 3.5 0 0 1 7 0M16 4a3.5 3.5 0 0 1 0 7m1 4q5 0 5 6",
  room: "M4 4h16q2 0 2 2v10q0 2-2 2H9l-6 4V6q0-2 1-2Z",
  board: "M4 3h16v18H4zM8 8h8m-8 4h8m-8 4h5",
  mic: "M9 5a3 3 0 0 1 6 0v7a3 3 0 0 1-6 0zM5 11a7 7 0 0 0 14 0m-7 7v4",
  audio: "M3 10v4m5-9v14m4-11v8m4-13v18m5-12v6",
  stop: "M7 7h10v10H7z",
  server: "M3 4h18v6H3zM3 14h18v6H3zM7 7h1m-1 10h1",
  add: "M12 5v14M5 12h14",
  send: "M12 20V4m-7 7 7-7 7 7",
  menu: "M4 6h16M4 12h16M4 18h16",
  sidebar: "M4 4h16v16H4zM9 4v16",
  back: "M19 12H5m7-7-7 7 7 7",
  write: "M12 20h9M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z",
  image: "M3 3h18v18H3zM3 18l6-6 4 4 3-3 5 5M16 8h.01",
  close: "M6 6l12 12M6 18 18 6",
  logout: "M10 4H4v16h6m-1-8h12m-5-5 5 5-5 5",
  key: "M15 15a6 6 0 1 0-6-6L2 16v5h5v-3h3v-3Z",
  chat: "M5 3h15v13H9l-5 4V3Zm4 5h7m-7 4h4",
  star: "M12 2l3.09 6.26L22 9.27l-5 4.87 1.18 6.88L12 17.77l-6.18 3.25L7 14.14 2 9.27l6.91-1.01L12 2Z",
  refresh: "M21 12a9 9 0 1 1-2.64-6.36L21 8m0-5v5h-5",
  thumbUp: "M7 22H4a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2h3m7-2V5a3 3 0 0 0-3-3l-4 9v11h11.28a2 2 0 0 0 2-1.7l1.38-9a2 2 0 0 0-2-2.3H14z",
  thumbDown: "M17 2h3a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2h-3m-7 2v4a3 3 0 0 0 3 3l4-9V2H5.72a2 2 0 0 0-2 1.7l-1.38 9a2 2 0 0 0 2 2.3H10z",
  trash: "M4 6h16M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7",
};
const icon = (k) =>
  '<svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="' +
  icons[k] +
  '"/></svg>';
const brand = '<div class="brand"><img src="./icon-192.png" alt="">DKST Agent Room</div>';
let toastTimer;
function notify(msg) {
  const t = $("toast");
  ($("dialog").open ? $("dialog") : document.body).append(t);
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (t.hidden = true), 3500);
}
function modal(title, body, submit, action = "저장") {
  const d = $("dialog");
  document.body.append($("toast"));
  d.onclose = () => {
    const t = $("toast");
    if (t && d.contains(t)) document.body.append(t);
    d.innerHTML = "";
  };
  d.innerHTML =
    '<div class="between"><h2>' +
    esc(title) +
    '</h2><button aria-label="닫기" id="close">' +
    icon("close") +
    "</button></div>" +
    (submit
      ? '<form id="entry"><div class="modal-body stack">' +
        body +
        '</div><button class="primary">' +
        action +
        "</button></form>"
      : '<div class="modal-body">' + body + '</div>');
  $("close").onclick = () => d.close();
  if (submit)
    d.querySelector("form").onsubmit = async (e) => {
      e.preventDefault();
      let btn = e.submitter;
      btn.disabled = true;
      try {
        const form = new FormData(e.target);
        if ((await submit(Object.fromEntries(form), form)) !== false) d.close();
      } catch (err) {
        notify(err.message);
      } finally {
        btn.disabled = false;
      }
    };
  if (!d.open) d.showModal();
}
const field = (name, title, value = "", type = "text", attrs = "") =>
  "<label>" +
  title +
  '<input name="' +
  name +
  '" type="' +
  type +
  '" value="' +
  esc(value) +
  '" ' +
  attrs +
  "></label>";
const check = (name, value, title, on = false) =>
  '<label class="check"><input type="checkbox" name="' +
  name +
  '" value="' +
  esc(value) +
  '" ' +
  (on ? "checked" : "") +
  ">" +
  esc(title) +
  "</label>";
const select = (name, title, options, val) =>
  "<label>" +
  title +
  '<select name="' +
  name +
  '">' +
  Object.entries(options)
    .map(
      ([k, v]) =>
        '<option value="' +
        esc(k) +
        '" ' +
        (k == val ? "selected" : "") +
        ">" +
        esc(v) +
        "</option>",
    )
    .join("") +
  "</select></label>";
window.onunhandledrejection = (e) => notify(e.reason.message);

const leaderBadge =
  '<span class="leader-badge" title="팀장" aria-label="팀장"><svg aria-hidden="true" viewBox="0 0 24 24" fill="currentColor"><path d="' +
  icons.star +
  '"/></svg></span>';

function avatarMarkup(name, photo, extra = "", leader = false) {
  const image = /^[a-f0-9]{64}$/.test(photo) ? "/avatar/" + photo :
    /^data:image\/(png|gif|webp);base64,[a-zA-Z0-9+/=]+$/.test(photo) ? photo : "";
  const inner = '<span aria-hidden="true" class="avatar ' + extra +
    (image ? ' has-photo" style="background-image:url(' + image + ')"' : '"') +
    '>' + esc((name || "?")[0]) + '</span>';
  return leader ? '<span class="avatar-wrap">' + inner + leaderBadge + '</span>' : inner;
}
