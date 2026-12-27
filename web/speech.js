let audioContext, playing, stopRecording, finishDeviceSpeech, speechButton;
let speechGeneration = 0;
let speechQueue = Promise.resolve();
const mic = $("mic");
mic.innerHTML = icon("mic");

function setSpeechButton(btn, active) {
  if (!btn) return;
  if (active) {
    if (speechButton && speechButton !== btn) setSpeechButton(speechButton, false);
    speechButton = btn;
    btn.classList.add("playing");
    btn.innerHTML = icon("stop");
    btn.title = "재생 정지";
    btn.setAttribute("aria-label", "재생 정지");
    btn.setAttribute("aria-pressed", "true");
  } else {
    if (speechButton === btn) speechButton = null;
    btn.classList.remove("playing");
    btn.innerHTML = icon("audio");
    btn.title = "소리 내어 읽기";
    btn.setAttribute("aria-label", "소리 내어 읽기");
    btn.removeAttribute("aria-pressed");
  }
}

function enableAudio() {
  if (!window.AudioContext) return;
  audioContext ??= new AudioContext();
  if (audioContext.state === "suspended") audioContext.resume().catch(() => {});
}

// A restored session may need a user gesture before the first automatic reply.
document.addEventListener("click", () => {
  if (preferences.autoplay === "on" && !isAgent()) enableAudio();
});

function stopSpeech() {
  speechGeneration++;
  speechQueue = Promise.resolve();
  setSpeechButton(speechButton, false);
  try { playing?.stop(); } catch {}
  playing = null;
  finishDeviceSpeech?.();
  finishDeviceSpeech = null;
  window.speechSynthesis?.cancel();
}

// Device speech uses the rendered message. Keep link labels and paragraph breaks,
// but do not send literal addresses or code blocks to the device's speech engine.
function deviceSpeechText(copy) {
  const content = copy.cloneNode(true);
  content.querySelectorAll("pre").forEach(el => el.remove());
  content.querySelectorAll("br,p,li,tr,td,th,blockquote,h1,h2,h3,h4,h5,h6").forEach(el => el.after(" "));
  content.querySelectorAll("a").forEach(el => {
    if (/^(?:https?:\/\/|mailto:|www\.)/i.test(el.textContent.trim())) el.replaceWith(" ");
  });
  const text = content.textContent
    .replace(/(?:\b(?:https?|ftps?|wss?|file):\/\/|www\.|mailto:)[^\s<>"'`“”‘’,，。]+/gi, " ")
    .replace(/[a-z0-9_.+-]+@[a-z0-9.-]+\.[a-z]{2,}/gi, " ")
    .replace(/\b(?:[a-z0-9-]+\.)+(?:com|org|net|edu|gov|info|biz|app|dev|io|ai|kr|jp|uk|me|co|xyz|ly|tv|cloud|shop|site|tech|gg)\b(?::\d+)?(?:[/?#][^\s<>"'`(),，。]*)?/gi, " ")
    .replace(/[0-9#*]\uFE0F?\u20E3|[\p{Extended_Pictographic}\p{Regional_Indicator}\p{Emoji_Modifier}\u200D\uFE0F\u{E0020}-\u{E007F}]+|[ㅋㅎㅠㅜ]{2,}/gu, " ")
    .replace(/\s+/g, " ").replace(/\s+([.,?!])/g, "$1").trim();
  return /[\p{L}\p{N}]/u.test(text) ? text : "";
}

async function speechBuffer(context, v) {
  const bytes = Uint8Array.from(atob(v.pcm), c => c.charCodeAt(0)).buffer;
  let data;
  if (v.format === "s16") data = Float32Array.from(new Int16Array(bytes), x => x / 32767);
  else if (v.format === "mulaw") data = Float32Array.from(new Int8Array(bytes),
    x => Math.sign(x) * (256 ** (Math.abs(x) / 127) - 1) / 255);
  else data = new Float32Array(bytes);

  // BufferSource can use linear interpolation at playback time, which mirrors
  // high frequencies into the output. Decode float WAV at the device rate first.
  if (v.rate !== context.sampleRate) {
    const wav = new ArrayBuffer(44 + data.byteLength);
    const header = new DataView(wav);
    header.setUint32(0, 0x52494646); // RIFF
    header.setUint32(4, wav.byteLength - 8, true);
    header.setUint32(8, 0x57415645); // WAVE
    header.setUint32(12, 0x666d7420); // fmt
    header.setUint32(16, 16, true);
    header.setUint16(20, 3, true); // IEEE float
    header.setUint16(22, 1, true);
    header.setUint32(24, v.rate, true);
    header.setUint32(28, v.rate * 4, true);
    header.setUint16(32, 4, true);
    header.setUint16(34, 32, true);
    header.setUint32(36, 0x64617461); // data
    header.setUint32(40, data.byteLength, true);
    new Float32Array(wav, 44).set(data);
    try {
      return await context.decodeAudioData(wav);
    } catch {
      // Some browsers cannot decode floating-point WAV. Keep PCM playback available.
    }
  }
  const buf = context.createBuffer(1, data.length, v.rate);
  buf.copyToChannel(data, 0);
  return buf;
}

function queueSpeech(m, btn, manual = false) {
  if (manual && speechButton === btn) {
    stopSpeech();
    return;
  }
  if (mic.disabled || stopRecording) {
    if (manual) notify("음성 입력이 끝난 후 재생하세요.");
    return;
  }
  if (manual) {
    stopSpeech();
    enableAudio();
    setSpeechButton(btn, true);
  }
  const id = speechGeneration;
  speechQueue = speechQueue.then(async () => {
    const current = () => id === speechGeneration && btn.isConnected && room === m.room;
    try {
      if (!current()) return;
      if (!audioContext || audioContext.state !== "running") {
        enableAudio();
        if (audioContext?.state !== "running" && !manual)
          return notify("자동 재생을 시작하려면 화면을 한 번 눌러 주세요.");
      }
      setSpeechButton(btn, true);
      const v = await api("tts", { room, id: m.id, quality: preferences.quality });
      if (!current()) return;
      if (v.skipped) return;
      const buf = await speechBuffer(audioContext, v);
      if (!current()) return;
      const src = audioContext.createBufferSource();
      src.buffer = buf;
      src.connect(audioContext.destination);
      playing = src;
      await new Promise(resolve => {
        src.onended = resolve;
        src.start();
      });
      if (playing === src) playing = null;
    } catch {
      if (!current()) return;
      const text = deviceSpeechText(btn.closest("article").querySelector(".copy"));
      if (!text) return;
      if (!window.speechSynthesis) return notify("사용 가능한 음성 엔진이 없습니다.");
      setSpeechButton(btn, true);
      const voice = new SpeechSynthesisUtterance(text);
      voice.lang = "ko-KR";
      notify("기기 음성으로 재생합니다.");
      await new Promise(resolve => {
        finishDeviceSpeech = resolve;
        voice.onend = voice.onerror = resolve;
        speechSynthesis.speak(voice);
      });
      if (current()) finishDeviceSpeech = null;
    } finally {
      if (id === speechGeneration && speechButton === btn) setSpeechButton(btn, false);
    }
  }).catch(err => notify(err.message));
}

async function transcribeRecording(samples, rate) {
  const count = samples.reduce((total, chunk) => total + chunk.length, 0);
  if (!count) throw Error("녹음된 소리가 없습니다.");
  const off = new OfflineAudioContext(1, Math.ceil(count * 16000 / rate), 16000);
  const src = off.createBufferSource();
  src.buffer = off.createBuffer(1, count, rate);
  let offset = 0;
  for (const chunk of samples) {
    src.buffer.copyToChannel(chunk, 0, offset);
    offset += chunk.length;
  }
  src.connect(off.destination);
  src.start();
  const mono = (await off.startRendering()).getChannelData(0);
  const bytes = new Uint8Array(Int16Array.from(mono, x => Math.min(1, Math.max(-1, x)) * 32767).buffer);
  let raw = "";
  for (let i = 0; i < bytes.length; i += 16384)
    raw += String.fromCharCode(...bytes.subarray(i, i + 16384));
  return api("stt", { pcm: btoa(raw) });
}

function applyTranscript(text) {
  const clean = (text || "").trim();
  if (!clean) return notify("음성을 인식하지 못했습니다. 다시 말씀해 주세요.");
  draft.value += (draft.value && !/\s$/.test(draft.value) ? " " : "") + clean;
  resize();
  updateClearButton?.();
  if (preferences.sttSubmit === "auto") $("composer").requestSubmit();
  else draft.focus();
}

mic.onclick = async () => {
  if (stopRecording) return stopRecording();
  const stamp = epoch;

  if (preferences.sttEngine === "browser") {
    const SpeechRecognition = window.SpeechRecognition || window.webkitSpeechRecognition;
    if (!SpeechRecognition) {
      return notify("이 브라우저는 브라우저 STT를 지원하지 않습니다. 채팅 설정에서 서버 STT로 변경하세요.");
    }
    stopSpeech();
    const recognition = new SpeechRecognition();
    recognition.lang = "ko-KR";
    recognition.continuous = false;
    recognition.interimResults = true;
    let finalText = "", interimText = "", cancelled = false, errored = false, finished = false, stopping = false;
    const cleanup = () => {
      mic.classList.remove("active");
      if (stopRecording === stop) stopRecording = null;
    };
    const stop = (cancel = false) => {
      if (finished) return;
      if (cancel) {
        cancelled = true;
        finished = true;
        cleanup();
        try { recognition.abort(); } catch {}
        return;
      }
      if (stopping) return;
      stopping = true;
      try { recognition.stop(); } catch {}
    };
    recognition.onresult = (e) => {
      let finalChunk = "", interimChunk = "";
      for (let i = 0; i < e.results.length; i++) {
        const res = e.results[i];
        const part = res[0]?.transcript || "";
        if (res.isFinal) finalChunk += part;
        else interimChunk += part;
      }
      finalText = finalChunk;
      interimText = interimChunk;
    };
    recognition.onerror = (e) => {
      errored = true;
      if (e.error === "aborted" && cancelled) return;
      if (e.error === "not-allowed" || e.error === "service-not-allowed") {
        notify("브라우저에서 마이크 권한을 허용하세요.");
      } else if (e.error === "no-speech") {
        notify("음성을 인식하지 못했습니다. 다시 말씀해 주세요.");
      } else if (e.error !== "aborted") {
        notify("음성 입력 실패 · " + e.error);
      }
    };
    recognition.onend = () => {
      if (finished) return;
      finished = true;
      cleanup();
      if (cancelled || stamp !== epoch) return;
      const text = (finalText || interimText).trim();
      if (!text) {
        if (!errored) notify("음성을 인식하지 못했습니다. 다시 말씀해 주세요.");
        return;
      }
      applyTranscript(text);
    };
    stopRecording = stop;
    mic.classList.add("active");
    try {
      recognition.start();
      notify("듣고 있습니다 · 말이 끝나면 자동으로 입력됩니다.");
    } catch (err) {
      finished = true;
      cleanup();
      notify("음성 입력 실패 · " + err.message);
    }
    return;
  }

  if (!navigator.mediaDevices?.getUserMedia || !window.AudioContext)
    return notify("HTTPS 접속과 마이크 지원을 확인하세요.");
  let stream, source, processor, timer;
  const release = () => {
    clearTimeout(timer);
    processor?.disconnect();
    source?.disconnect();
    stream?.getTracks().forEach(t => t.stop());
    mic.classList.remove("active");
    stopRecording = null;
  };
  mic.disabled = true;
  try {
    stopSpeech();
    enableAudio();
    stream = await navigator.mediaDevices.getUserMedia({
      audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
    });
    if (stamp !== epoch) return release();
    const chunks = [];
    const rate = audioContext.sampleRate;
    let speechStart = 0, speechDetected = false, silenceStart = 0;
    source = audioContext.createMediaStreamSource(stream);
    processor = audioContext.createScriptProcessor(4096, 1, 1);
    processor.onaudioprocess = e => {
      const data = e.inputBuffer.getChannelData(0).slice();
      chunks.push(data);
      let sum = 0;
      for (let i = 0; i < data.length; i++) sum += data[i] * data[i];
      const rms = Math.sqrt(sum / data.length);
      const now = performance.now();
      if (rms > 0.015) {
        if (!speechStart) speechStart = now;
        if (!speechDetected && now - speechStart >= 150) speechDetected = true;
        silenceStart = 0;
      } else if (speechDetected) {
        if (!silenceStart) silenceStart = now;
        else if (now - silenceStart >= 1500) stopRecording?.();
      } else {
        speechStart = 0;
      }
    };
    source.connect(processor);
    processor.connect(audioContext.destination);
    stopRecording = async (cancel = false) => {
      release();
      if (cancel || stamp !== epoch) return;
      mic.disabled = true;
      notify("음성을 텍스트로 변환하고 있습니다.");
      try {
        const v = await transcribeRecording(chunks, rate);
        if (stamp !== epoch) return;
        applyTranscript(v.text);
      } catch (err) { notify("음성 입력 실패 · " + err.message); }
      finally { mic.disabled = false; }
    };
    mic.classList.add("active");
    notify("듣고 있습니다 · 말이 끝나면 자동으로 변환합니다.");
    timer = setTimeout(() => stopRecording?.(), 60000);
  } catch (err) {
    release();
    notify(err.name === "NotAllowedError" ? "브라우저에서 마이크 권한을 허용하세요." : "녹음 실패 · " + err.message);
  } finally {
    mic.disabled = false;
  }
};
window.addEventListener("pagehide", () => stopRecording?.(true));
