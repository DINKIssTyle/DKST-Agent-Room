"""Offline Korean speech bridge. Input and output are JSON, audio is base64 PCM."""
import base64
import datetime
import io
import json
import sys
import re
import hashlib
import zlib
from pathlib import Path


def download():
    from huggingface_hub import snapshot_download
    if engine == "tts":
        snapshot_download("bgub/pokka", revision="b446ce463298e0b45565b8885c6ab5d74b5e141e",
                          local_dir=model, allow_patterns=["pokka-mini-q8/*"])
        # Do not retire the old engine until local Korean synthesis succeeds.
        process({"text": "안녕하세요.", "quality": "s16"})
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
    groups = []
    if not 0 <= n < 10**20:
        return str(n)
    for scale in ('', '만', '억', '조', '경'):
        n, group = divmod(n, 10000)
        if group:
            words = []
            for place, unit in enumerate(('', '십', '백', '천')):
                group, digit = divmod(group, 10)
                if digit:
                    words.append(('' if digit == 1 and place else _KO_SINO_DIGITS[digit]) + unit)
            value = ''.join(reversed(words))
            groups.append(('' if value == '일' and scale == '만' else value) + scale)
        if not n:
            break
    return ''.join(reversed(groups))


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


# Remove chat markup before punctuation or numeric conversion can split an address.
_LINK = re.compile(r'!?\[([^\]\n]*)\]\((?:[^()\n]|\([^()\n]*\))*\)')
_ADDRESS = re.compile(
    r"""(?ix)
    (?: (?:https?|ftps?|wss?|file):// | www\. | mailto: )
        (?:[^\s<>"'`{}()“”‘’,，。]|\([^()\s]*\))+
    | (?<![a-z0-9_.+-]) [a-z0-9_.+-]+ @ [a-z0-9.-]+ \.[a-z]{2,}
    | (?<![a-z0-9_.-]) (?:[a-z0-9-]+\.)+
        (?:com|org|net|edu|gov|info|biz|app|dev|io|ai|kr|jp|uk|me|co|xyz|ly|tv|cloud|shop|site|tech|gg)
        (?![a-z0-9_-]) (?::\d+)? (?:[/?\#][^\s<>"'`\[\]{}(),，。]*)?
    """
)
_KEYCAP = re.compile(r'[0-9#*]\ufe0f?\u20e3')
_CHAT_REACTION = re.compile(r'[ㅋㅎㅠㅜ]{2,}')
_ABBREVIATIONS = {
    'AI': '에이아이', 'API': '에이피아이', 'TTS': '티티에스', 'STT': '에스티티',
    'MCP': '엠씨피', 'CPU': '씨피유', 'GPU': '지피유', 'URL': '유알엘',
    'PDF': '피디에프', 'USB': '유에스비', 'UI': '유아이', 'UX': '유엑스',
}
_ABBREVIATION = re.compile(r'(?<![a-zA-Z])(' + '|'.join(_ABBREVIATIONS) + r')(?![a-zA-Z])')


def spoken_lines(text):
    fence = ''
    for line in text.splitlines():
        marker = re.match(r'^\s*(`{3,}|~{3,})', line)
        if fence:
            if marker and marker[1].startswith(fence) and not line[marker.end():].strip():
                fence = ''
            continue
        if marker:
            fence = marker[1]
            continue
        if re.match(r'^\s*\[[^\]]+\]:\s*\S+', line):
            continue
        line = _LINK.sub(r'\1', line)
        line = _ADDRESS.sub(lambda m: ' ' + (m[0][-1] if m[0][-1] in '.,!?' else ''), line)
        line = re.sub(r'\[([^\]]+)\]\[[^\]]*\]', r'\1', line)
        line = _KEYCAP.sub(' ', line)
        line = _CHAT_REACTION.sub(' ', line)
        line = re.sub(r'^\s*[-*+]\s+\[[ xX]\]\s*', '', line)
        yield _LIST_PREFIX_RE.sub('', line)


_DATE = re.compile(r'(?<!\d)(\d{4})([-./])(\d{1,2})\2(\d{1,2})(?!\d)')
_UNITS = {
    '원': '원', '달러': '달러', 'km/h': '킬로미터', 'GHz': '기가헤르츠', 'MHz': '메가헤르츠',
    'Hz': '헤르츠', 'GB': '기가바이트', 'MB': '메가바이트', 'KB': '킬로바이트',
    'TB': '테라바이트', 'kg': '킬로그램', 'km': '킬로미터', 'cm': '센티미터',
    'mm': '밀리미터', 'ml': '밀리리터', 'mL': '밀리리터', 'ms': '밀리초',
    '℃': '도', '°C': '도', '°': '도', '%': '퍼센트',
}
_MEASURE = re.compile(r'(?<![\d.])([+−-]?\d+(?:\.\d+)?)\s*(' +
                      '|'.join(_UNITS) + r')(?![A-Za-z])')


def _spoken_month(month):
    return {6: '유', 10: '시'}.get(month, _korean_sino_number(month)) + '월'


def _spoken_date(match):
    try:
        date = datetime.date(int(match[1]), int(match[3]), int(match[4]))
    except ValueError:
        return match[0]
    return f'{_korean_sino_number(date.year)}년 {_spoken_month(date.month)} {_korean_sino_number(date.day)}일'


def _spoken_measure(match):
    value, unit = match.groups()
    sign = {'-': '마이너스 ', '−': '마이너스 ', '+': '플러스 '}.get(value[0], '')
    whole, dot, fraction = value.lstrip('+-−').partition('.')
    number = _korean_sino_number(int(whole)) if len(whole) <= 20 else whole
    if dot:
        number += ' 점 ' + ''.join('영일이삼사오육칠팔구'[int(c)] for c in fraction)
    prefix = '시속 ' if unit == 'km/h' and not match.string[:match.start()].rstrip().endswith('시속') else ''
    return prefix + sign + number + ' ' + _UNITS[unit]


def normalize_korean_values(text):
    text = _DATE.sub(_spoken_date, text)
    text = re.sub(r'(?<!\d)0?([1-9]|1[0-2])월', lambda m: _spoken_month(int(m[1])), text)
    text = re.sub(r'(?<=\d),(?=\d{3}(?!\d))', '', text)
    text = re.sub(r'([₩$])(\d+(?:\.\d+)?)', lambda m: m[2] + ('원' if m[1] == '₩' else ' 달러'), text)
    text = re.sub(r'(?<=\d)\s*[~～–]\s*(?=\d)', '에서 ', text)
    text = _MEASURE.sub(_spoken_measure, text)
    text = re.sub(r'(?<![\w.])[−-](?=\d)', '마이너스 ', text)
    return _ABBREVIATION.sub(lambda m: _ABBREVIATIONS[m[0]], text)


def preprocess_korean_text(text):
    """Run Korean time, counter, special-character silencing, and whitespace normalization in order."""
    raw = str(text or '')
    if not raw:
        return ''
    # Interpret meaningful numeric symbols before silencing punctuation.
    out = normalize_korean_times(normalize_korean_values(raw))
    # Native counters are applied after time conversion.
    out = re.sub(r'(?<![0-9.,])([1-9][0-9]?)\s?개월',
                 lambda m: _korean_sino_number(int(m[1])) + ' 개월', out)
    out = normalize_korean_counters(out)
    # Silence undefined special characters
    out = _KO_SILENT_SYMBOL_RE.sub(' ', out)
    # Normalize whitespace and punctuation spacing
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
    current = ''
    for line in spoken_lines(text):
        line = preprocess_korean_text(line)
        line = re.sub(r'([.,?!])\1+', r'\1', line)
        line = line.lstrip('.,?! ')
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
    # Korean preprocessing: an unpunctuated ASCII ending would regain a spoken dot.
    text = re.sub(r'(?<=[A-Za-z0-9])\.(?=\s)', ',', text)
    return re.sub(r'([A-Za-z0-9])\.?$', r'\1!', text)


def synthesize(tts, data, voice, chunks=None):
    import numpy as np
    rate = tts.SAMPLE_RATE
    parts = []
    if chunks is None:
        chunks = speech_chunks(data["text"])
    for chunk in chunks:
        samples = np.array(tts.generate(chunk, lang='ko', voice=voice)[0], dtype='<f4').reshape(-1)
        if not samples.size or not np.isfinite(samples).all() or not samples.any():
            raise ValueError("Invalid Pokka audio")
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
        chunks = list(speech_chunks(data["text"]))
        if not chunks:
            return {"skipped": True}
        from pokka import PokkaTTS
        tts = PokkaTTS.from_pretrained(model / "pokka-mini-q8", backend="cpu")
        voice = data.get("voice") or "ko"
        if data.get("reference"):
            import soundfile as sf
            raw = base64.b64decode(data["reference"], validate=True)
            with sf.SoundFile(io.BytesIO(raw)) as src:
                sr = src.samplerate
                if src.channels > 2 or not 8000 <= sr <= 192000:
                    raise ValueError("unsupported channel count or sample rate")
                clip = src.read(sr * 5, dtype="float32", always_2d=True).mean(axis=1)
            if len(clip) < sr or not np.isfinite(clip).all() or np.max(np.abs(clip)) < 0.001:
                raise ValueError("short, invalid or silent clip")
            voice = tts.encode_voice(clip, sample_rate=sr)
            result = synthesize(tts, data, voice, chunks)
            buf = io.BytesIO()
            np.save(buf, voice, allow_pickle=False)
            result["embedding"] = base64.b64encode(buf.getvalue()).decode()
            return result
        if data.get("voice_file"):
            voice = np.load(data["voice_file"], allow_pickle=False)
            if voice.ndim != 2 or voice.shape[1] != 32 or not 1 <= len(voice) <= 64 or not np.isfinite(voice).all():
                raise ValueError("invalid voice")
        return synthesize(tts, data, voice, chunks)
    audio = np.frombuffer(base64.b64decode(data["pcm"], validate=True), dtype="<i2").astype(np.float32) / 32768
    return {"text": transcribe(audio, model)}


if __name__ == "__main__":
    engine, action, folder, output = sys.argv[1:]
    root = Path(folder)
    model = root / "model"
    if action == "install":
        download()
    else:
        Path(output).write_text(json.dumps(process(json.load(sys.stdin))), encoding="utf-8")
