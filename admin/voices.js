function voiceUsage(users) {
  const counts = new Map();
  for (const user of users) {
    if (user.kind === "human" || user.kind === "deleted") continue;
    const id = user.voice || "ko";
    counts.set(id, (counts.get(id) || 0) + 1);
  }
  return counts;
}

function voiceLabel(id) {
  if (!id) return "기본 음성";
  const { builtin, custom } = state.voices;
  return [...builtin, ...custom].find(v => v.id === id)?.name || "이전 음성";
}

// Keep playback and unsaved previews scoped to the visible dialog page.
let leaveVoicePanel;
function voicePanel(title, body) {
  leaveVoicePanel?.();
  modal(title, '<div class="voice-panel stack">' + body +
    '<small role="status" aria-live="polite"></small></div>');
  const dialog = $("dialog");
  const panel = dialog.querySelector(".voice-panel");
  const status = panel.querySelector("[role=status]");
  const current = () => panel.isConnected && dialog.open;
  let context, source, draft;
  function discard() {
    if (draft) call("voice-discard", { draft }).catch(() => {});
    draft = null;
    source?.stop();
    source = null;
    status.textContent = "";
  }
  leaveVoicePanel = () => {
    discard();
    context?.close();
    leaveVoicePanel = null;
  };
  const close = dialog.onclose;
  dialog.onclose = () => { leaveVoicePanel?.(); close(); };
  async function play(request, label) {
    source?.stop();
    source = null;
    status.textContent = "음성 생성 중…";
    context ??= new AudioContext();
    await context.resume();
    const result = await request();
    if (!current()) {
      if (result.draft) await call("voice-discard", { draft: result.draft });
      return;
    }
    draft = result.draft;
    const samples = new Float32Array(Uint8Array.from(atob(result.pcm), c => c.charCodeAt(0)).buffer);
    const buffer = context.createBuffer(1, samples.length, result.rate);
    buffer.copyToChannel(samples, 0);
    const node = context.createBufferSource();
    node.buffer = buffer;
    node.connect(context.destination);
    node.onended = () => {
      if (node === source) {
        source = null;
        status.textContent = "재생 완료";
      }
    };
    source = node;
    node.start();
    status.textContent = label + " 재생 중…";
  }
  function bind(selector, action) {
    panel.querySelectorAll(selector).forEach(button => button.onclick = async () => {
      const controls = panel.querySelectorAll("button:enabled,input:enabled");
      controls.forEach(el => el.disabled = true);
      status.classList.remove("error");
      try {
        await action(button);
      } catch (err) {
        status.classList.add("error");
        status.textContent = err.message;
      } finally {
        controls.forEach(el => el.disabled = false);
      }
    });
  }
  return { panel, bind, play, discard, current, token: () => draft };
}

async function manageVoices() {
  const list = await call("voices");
  const usage = voiceUsage(state.users);
  const ready = state.speech.tts === "ready";
  const ui = voicePanel("저장한 음성 · " + list.custom.length,
    '<div class="between"><button class="outline" id="folder">음성 폴더 열기</button>' +
    '<button class="primary" id="clone"' + (ready ? "" : " disabled") + '>＋ 보이스 클론</button></div>' +
    (ready ? "" : "<small>Pokka Mini를 설치하면 음성을 만들고 들어볼 수 있습니다.</small>") +
    (list.custom.map((v, i) => {
      const count = usage.get(v.id);
      return '<div class="row voice-row"><div class="grow"><strong>' + esc(v.name) +
        '</strong><small>' + (count ? count + '명 사용 중' : '미지정') +
        '</small></div><button class="outline" data-play="' + i + '"' + (ready ? "" : " disabled") +
        '>▶ 예제</button><button class="error" data-remove="' + i + '">삭제</button></div>';
    }).join("") || '<small>저장한 음성이 없습니다.</small>'));
  ui.bind("#folder", () => openFolder("voices"));
  ui.bind("#clone", cloneVoice);
  ui.bind("[data-play]", button => {
    const v = list.custom[button.dataset.play];
    return ui.play(() => call("voice-example", { voice: v.id }), v.name);
  });
  ui.bind("[data-remove]", async button => {
    const v = list.custom[button.dataset.remove];
    const users = await call("voice-users", { voice: v.id });
    if (!ui.current()) return;
    const confirm = voicePanel("음성 삭제",
      '<strong>‘' + esc(v.name) + '’ 음성을 삭제할까요?</strong>' +
      (users.length ? '<p>' + users.map(u => esc(u.name)).join(", ") + ' 에이전트가 기본 음성으로 변경됩니다.</p>' : '') +
      '<small>삭제한 음성은 복구할 수 없습니다.</small><footer class="row"><button id="cancel-delete">취소</button>' +
      '<button class="error" id="delete-voice">삭제</button></footer>');
    confirm.bind("#cancel-delete", manageVoices);
    confirm.bind("#delete-voice", async () => {
      await save("voice-delete", { voice: v.id, users });
      if (confirm.current()) await manageVoices();
    });
  });
}

function cloneVoice() {
  const ui = voicePanel("보이스 클론",
    '<div class="sample stack">' + icon("audio") +
    '<input type="file" id="reference" hidden accept=".wav,.flac,.mp3,.ogg">' +
    '<button class="outline" id="choose-voice">음성 파일 선택</button><strong id="filename"></strong>' +
    '<small>WAV, FLAC, MP3, OGG · 최대 8MB<br>사용 권한이 있는 한 사람의 목소리를 선택하세요.<br>처음 5초를 사용합니다.</small></div>' +
    field("voiceName", "음성 이름", "", "text", 'maxlength="40" placeholder="예시 · 봄날"') +
    '<div><small>미리 듣기 예문</small>안녕하세요. 오늘 회의 내용을 정리해 드릴게요.</div>' +
    '<footer class="row"><button id="voice-list">목록</button><button class="outline" id="preview" disabled>▶ 미리 듣기</button>' +
    '<button class="primary" id="save-voice" disabled>저장</button></footer>');
  const input = $("reference"), name = ui.panel.querySelector("[name=voiceName]");
  const preview = $("preview"), submit = $("save-voice");
  $("choose-voice").onclick = () => input.click();
  input.onchange = () => {
    const file = input.files[0];
    ui.discard();
    submit.disabled = true;
    preview.disabled = true;
    $("filename").textContent = file?.name || "";
    if (!file) return;
    if (!/\.(wav|flac|mp3|ogg)$/i.test(file.name) || !file.size || file.size > 8 * 1024 * 1024) {
      notify("8MB 이하의 WAV, FLAC, MP3, OGG 파일을 선택하세요.");
      return;
    }
    name.value = file.name.replace(/\.[^.]+$/, "").slice(0, 40);
    preview.disabled = false;
  };
  ui.bind("#voice-list", manageVoices);
  ui.bind("#preview", async () => {
    const file = input.files[0];
    await ui.play(async () => {
      const reference = await new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(reader.result.split(",")[1]);
        reader.onerror = () => reject(reader.error);
        reader.readAsDataURL(file);
      });
      return call("voice-preview", { reference });
    }, "복제 음성");
    submit.disabled = !ui.token();
  });
  ui.bind("#save-voice", async () => {
    await save("voice-save", { draft: ui.token(), name: name.value.trim() });
    if (ui.current()) await manageVoices();
  });
}
