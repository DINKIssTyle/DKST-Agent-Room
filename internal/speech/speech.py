"""Offline Korean speech bridge. Input and output are JSON, audio is base64 PCM."""
import base64
import json
import sys
import re
import hashlib
import zlib
from pathlib import Path


def download():
    from huggingface_hub import snapshot_download
    if engine == "tts":
        snapshot_download("gradium/phonon-40m-ko", revision="465cbb073b089036a411a2b4884be569ef59cc3d",
                          local_dir=model, allow_patterns=["config.json", "tokenizer.json", "model.q8.gguf", "default-voice.safetensors"])
        names = ["m53CDWnTOObw46D8", "H0WjBRkRqKpzxPh5", "HCTEsoihszkrGi2w", "6IV9sp4Tw1mEQxLL", "aQtjZAz2UFAnBlsT", "QXVwBfAKlTCQJyrp"]
        snapshot_download("gradium/phonon-voices", revision="bedb08b99d9e5470eb17fc0005b0049c7e54f748",
                          local_dir=voices, allow_patterns=["voices.jsonl"] + [f"voices/{x}.safetensors" for x in names])
    else:
        snapshot_download("CohereLabs/cohere-transcribe-2.0-nano", revision="5c711e69110b7a9759876fe2e1ad4d831ab7bdc8",
                          local_dir=model, allow_patterns=["*.json", "*.safetensors", "*.model", "*.txt", "*.jinja"])
        import urllib.request
        url = ("https://raw.githubusercontent.com/snakers4/silero-vad/"
               "066409f3d9db45a30d21dfcbf9147826ffdd7052/src/silero_vad/data/silero_vad.onnx")
        with urllib.request.urlopen(url, timeout=60) as response:
            vad = response.read()
        if hashlib.sha256(vad).hexdigest() != VAD_HASH:
            raise ValueError("Silero VAD checksum mismatch")
        (model / "silero_vad.onnx").write_bytes(vad)


VAD_HASH = "1a153a22f4509e292a94e67d6f9b85e8deb25b4988682b7e174c65279d8788e3"

# Korean normalization and Silero filtering adapted from the DKST Gateway workers.
_LIST_PREFIX_RE = re.compile(r'^\s*(?:#{1,6}\s+|>\s*|[-*+•]\s+|\d+[.)]\s+)')


_KO_NATIVE_TENS = (
    '', '열', '스물', '서른', '마흔', '쉰', '예순', '일흔', '여든', '아흔',
)
_KO_NATIVE_ONES_MODIFIER = (
    '', '한', '두', '세', '네', '다섯', '여섯', '일곱', '여덟', '아홉',
)
_KO_SINO_DIGITS = (
    '', '일', '이', '삼', '사', '오', '육', '칠', '팔', '구',
)
_KO_TIME_RE = re.compile(
    r'(?<![0-9:])([0-1]?[0-9]|2[0-3]):([0-5][0-9])(?::([0-5][0-9]))?(?![0-9:])'
)
_KO_COUNTER_RE = re.compile(
    r'(?<![0-9.,])([1-9][0-9]?)\s?('
    r'시간|마리|켤레|송이|자루|가지|군데|조각|그릇|접시|봉지|상자|박스|포기|'
    r'개(?!월|국|년|소|사)|대(?![0-9])|번(?!지|가|호|선)|시(?!대|리즈)|'
    r'배(?!속|수|율)|명|권|잔|병|벌|장|채|척|살|달|곳|줄|알|통|판|쪽'
    r')'
)
_KO_SILENT_SYMBOL_RE = re.compile(r'(?:[^\w\s.,?!]|_)+', flags=re.UNICODE)
_KO_SPACE_BEFORE_PUNCT_RE = re.compile(r'\s+([.,?!])')


def _korean_native_modifier(n):
    if n < 1 or n > 99:
        return None
    if n == 20:
        return '스무'
    return _KO_NATIVE_TENS[n // 10] + _KO_NATIVE_ONES_MODIFIER[n % 10]


def _korean_sino_number(n):
    if n == 0:
        return '영'
    t, o = n // 10, n % 10
    head = '십' if t == 1 else (_KO_SINO_DIGITS[t] + '십' if t > 1 else '')
    return head + _KO_SINO_DIGITS[o]


def normalize_korean_times(text):
    """Convert H:MM, HH:MM, H:MM:SS time expressions into spoken Korean."""
    raw = str(text or '')
    if not raw:
        return ''

    def _replace(match):
        hour = int(match.group(1))
        minute = int(match.group(2))
        sec_str = match.group(3)
        parts = []
        if hour == 0:
            parts.append('영 시')
        elif hour <= 12:
            parts.append(f'{_korean_native_modifier(hour)} 시')
        else:
            parts.append(f'{_korean_sino_number(hour)} 시')
        if minute > 0:
            parts.append(f'{_korean_sino_number(minute)} 분')
        if sec_str is not None:
            second = int(sec_str)
            if second > 0:
                parts.append(f'{_korean_sino_number(second)} 초')
        return ' '.join(parts)

    return _KO_TIME_RE.sub(_replace, raw)


def normalize_korean_counters(text):
    """Convert Korean native-counter expressions (1~99, 1~12 for 시) into Hangul determiner form."""
    raw = str(text or '')
    if not raw:
        return ''

    def _replace(match):
        num = int(match.group(1))
        unit = match.group(2)
        if unit == '대' and num >= 10:
            return match.group(0)
        if unit == '배' and not 2 <= num <= 10:
            return match.group(0)
        if unit == '시' and num > 12:
            return match.group(0)
        word = _korean_native_modifier(num)
        if not word:
            return match.group(0)
        return f'{word} {unit}'

    return _KO_COUNTER_RE.sub(_replace, raw)


def preprocess_korean_text(text):
    """Run Korean time, counter, special-character silencing, and whitespace normalization in order."""
    raw = str(text or '')
    if not raw:
        return ''
    # 1. Korean time conversion (before ':' is silenced)
    out = normalize_korean_times(raw)
    # 2. Korean native counter conversion (after time conversion)
    out = re.sub(r'(?<![0-9.,])([1-9][0-9]?)\s?개월',
                 lambda m: _korean_sino_number(int(m[1])) + ' 개월', out)
    out = normalize_korean_counters(out)
    # 3. Silence undefined special characters
    out = _KO_SILENT_SYMBOL_RE.sub(' ', out)
    # 4. Normalize whitespace and punctuation spacing
    out = re.sub(r'\s+', ' ', out).strip()
    out = _KO_SPACE_BEFORE_PUNCT_RE.sub(r'\1', out)
    return out


class SpeechFilter:
    """Silero ONNX: 512 samples plus 64 samples of context at 16 kHz.

    Model contract: https://github.com/snakers4/silero-vad (MIT).
    This rejects non-speech; it does not isolate a voice from overlapping sounds.
    """
    def __init__(self, model_path):
        import onnxruntime as ort
        with open(model_path, 'rb') as model_file:
            digest = hashlib.sha256(model_file.read()).hexdigest()
        if digest != VAD_HASH:
            raise ValueError('Silero VAD model checksum mismatch; download STT again')
        options = ort.SessionOptions()
        options.intra_op_num_threads = options.inter_op_num_threads = 1
        self.session = ort.InferenceSession(model_path, sess_options=options, providers=['CPUExecutionProvider'])

    def apply(self, audio, mode='strict'):
        import numpy as np
        state = np.zeros((2, 1, 128), dtype=np.float32)
        sr = np.array(16000, dtype=np.int64)
        value = np.zeros((1, 576), dtype=np.float32)
        threshold = 0.75 if mode == 'strict' else 0.5
        voiced = []
        self.stats = {'speech_seconds': 0.0, 'speech_ratio': 0.0}
        total = len(audio)
        for offset in range(0, total, 512):
            end = offset + 512
            if end <= total:
                value[0, 64:] = audio[offset:end]
            else:
                n = total - offset
                value[0, 64:64 + n] = audio[offset:total]
                value[0, 64 + n:] = 0.0
            probability, state = self.session.run(None, {'input': value, 'state': state, 'sr': sr})
            voiced.append(float(probability.reshape(-1)[0]) >= threshold)
            value[0, :64] = value[0, 512:]
        self.stats = {'speech_seconds': min(len(audio)/16000, sum(voiced)*512/16000),
                      'speech_ratio': sum(voiced)/max(1,len(voiced))}
        run = longest = 0
        for speech in voiced:
            run = run + 1 if speech else 0
            longest = max(longest, run)
        if sum(voiced) < 12 or longest < 5:
            return np.empty(0, dtype=np.float32)
        # Trim only the outside boundaries. Collapsing internal pauses changes
        # speech timing and makes short, noisy continuous clips harder to decode.
        indices = np.flatnonzero(voiced)
        start = max(0, (int(indices[0]) - 5) * 512)
        end = min(len(audio), (int(indices[-1]) + 6) * 512)
        return audio[start:end]


def select_device_and_dtype(torch_mod):
    if torch_mod.cuda.is_available():
        bf16_ok = getattr(torch_mod.cuda, 'is_bf16_supported', lambda: False)()
        return 'cuda', (torch_mod.bfloat16 if bf16_ok else torch_mod.float16)
    mps = getattr(getattr(torch_mod, 'backends', None), 'mps', None)
    if mps is not None and mps.is_available():
        return 'mps', torch_mod.bfloat16
    return 'cpu', torch_mod.float32


def speech_chunks(text, limit=120):
    text = re.sub(r'!?\[([^\]]*)\]\([^)]+\)', r'\1', text)
    current = ''
    for line in text.splitlines():
        line = preprocess_korean_text(_LIST_PREFIX_RE.sub('', line))
        line = re.sub(r'([.,?!])\1+', r'\1', line)
        if not re.search(r'\w', line):
            continue
        if line[-1].isalnum():
            line += '.'
        for sentence in re.split(r'(?<=[.!?])\s+', line):
            if len(current) + len(sentence) + 1 > limit and current:
                yield finish_chunk(current)
                current = ''
            while len(sentence) > limit:
                cut = sentence.rfind(' ', 0, limit)
                if cut < limit // 2:
                    cut = limit - 1
                yield finish_chunk(sentence[:cut])
                sentence = sentence[cut:].lstrip()
            current = (current + ' ' + sentence).strip()
    if current:
        yield finish_chunk(current)


def finish_chunk(text):
    # Mirror Apple xn-ptts: an unpunctuated ASCII ending would regain a spoken dot.
    text = re.sub(r'(?<=[A-Za-z0-9])\.(?=\s)', ',', text)
    return re.sub(r'([A-Za-z0-9])\.?$', r'\1!', text)


def synthesize(tts, data, voice):
    import numpy as np
    rate = int(tts.sample_rate or 24000)
    parts = []
    for chunk in speech_chunks(data["text"]):
        samples = np.array(tts.synth(chunk, voice=voice), dtype='<f4').reshape(-1)
        if not samples.size or not np.isfinite(samples).all():
            raise ValueError("Invalid Phonon audio")
        # Avoid hard edges between independently generated waveforms.
        n = min(rate // 200, len(samples) // 2)
        if n:
            fade = np.linspace(0, 1, n)
            samples[:n] *= fade
            samples[-n:] *= fade[::-1]
        if parts:
            parts.append(np.zeros(rate // 12, dtype='<f4'))
        parts.append(samples)
    audio = np.concatenate(parts)
    audio /= max(1, np.max(np.abs(audio)) / 0.98)
    fmt = data.get("quality", "f32")
    if fmt == "s16":
        audio = np.rint(audio * 32767).astype('<i2')
    elif fmt == "mulaw":
        audio = np.rint(np.sign(audio) * np.log1p(255 * np.abs(audio)) * (127 / np.log(256))).astype('i1')
    return {"rate": rate, "format": fmt, "pcm": base64.b64encode(audio.tobytes()).decode()}


def _move_batch(inputs, dev, dt):
    batch = {}
    for key, value in inputs.items():
        if key == "audio_chunk_index":
            continue
        if hasattr(value, "to"):
            is_floating = getattr(value, "is_floating_point", None)
            if callable(is_floating) and is_floating():
                batch[key] = value.to(dev, dtype=dt)
            else:
                batch[key] = value.to(dev)
        else:
            batch[key] = value
    return batch


def transcribe(audio, model):
    import numpy as np
    if not len(audio) or np.sqrt(np.mean(audio * audio)) < 0.001:
        return ""
    vad = model / 'silero_vad.onnx'
    if vad.exists():  # Existing installations may predate the filter.
        audio = SpeechFilter(str(vad)).apply(audio)
        if not len(audio):
            return ""
    import torch
    from transformers import AutoModelForSpeechSeq2Seq, AutoProcessor
    torch.set_num_threads(4)
    processor = AutoProcessor.from_pretrained(str(model), local_files_only=True)
    inputs = processor.apply_transcription_request(audio, language="ko", transcript_mode="clean")
    index = inputs.get("audio_chunk_index")
    budget = min(640, max(64, len(audio) // 800))
    device, dtype = select_device_and_dtype(torch)
    candidates = [(device, dtype)]
    if device == "mps":
        candidates.append(("mps", torch.float16))
    if device != "cpu":
        candidates.append(("cpu", torch.float32))
    for dev, dt in candidates:
        try:
            net = AutoModelForSpeechSeq2Seq.from_pretrained(str(model), dtype=dt, local_files_only=True).to(dev).eval()
            batch = _move_batch(inputs, net.device, net.dtype)
            with torch.inference_mode():
                tokens = net.generate(**batch, max_new_tokens=budget)
            break
        except (RuntimeError, TypeError, ValueError) as exc:
            print(f"STT candidate ({dev}, {dt}) failed: {type(exc).__name__}: {exc}", file=sys.stderr)
            if dev == "cpu":
                raise
    decoded = processor.decode(tokens, skip_special_tokens=True, audio_chunk_index=index)
    if isinstance(decoded, (list, tuple)):
        decoded = decoded[0] if decoded else ""
    text = str(decoded or "").strip()
    raw = text.encode()
    words = re.findall(r'\w+', text.lower())
    if len(words) >= 6 and max(words.count(w) for w in set(words)) >= len(words) * 0.7:
        return ""
    if len(raw) > 80 and len(raw) > 2.4 * len(zlib.compress(raw)):
        return ""
    return text


def process(data):
    import numpy as np
    if engine == "tts":
        import ptts
        ptts.set_num_threads(4)
        tts = ptts.TTS(str(model), lang="ko", voice_catalog=str(voices))
        voice = data.get("voice") or "default"
        if data.get("voice_file"):
            voice = "dkst_custom_voice"
            tts.add_voice(voice, data["voice_file"])
        return synthesize(tts, data, voice)
    audio = np.frombuffer(base64.b64decode(data["pcm"], validate=True), dtype="<i2").astype(np.float32) / 32768
    return {"text": transcribe(audio, model)}


if __name__ == "__main__":
    engine, action, folder, output = sys.argv[1:]
    root = Path(folder)
    model = root / "model"
    voices = root / "voices"
    if action == "install":
        download()
    else:
        Path(output).write_text(json.dumps(process(json.load(sys.stdin))), encoding="utf-8")
