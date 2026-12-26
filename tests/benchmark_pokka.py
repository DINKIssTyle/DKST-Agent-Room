"""Run with the Pokka environment's Python. Pass one or more local bundle paths."""
import base64
import json
import os
import platform
import subprocess
import sys
import tempfile
import wave
import time
from pathlib import Path

import psutil

BRIDGE = Path(__file__).resolve().parents[1] / "internal" / "speech"
SHORT = "안녕하세요. 오늘 회의 내용을 정리해 드릴게요."
LONG = ("다음 회의는 오후 3시 20분에 시작합니다. 준비한 자료 2개를 확인해 주세요. "
        "이번 주에는 음성 합성 속도와 한국어 발음을 비교하고 다음 주에는 결과를 공유하겠습니다. " + SHORT)


def trial(bundle, text, voice, dest):
    # Include interpreter startup, model load, normalization and PCM serialization.
    worker = """
import sys, json
from pathlib import Path
sys.path.insert(0, sys.argv[1])
import speech
from pokka import PokkaTTS
tts = PokkaTTS.from_pretrained(Path(sys.argv[2]), backend="cpu")
voice = tts.encode_voice(sys.argv[3]) if sys.argv[3] else "ko"
result = speech.synthesize(tts, {"text":sys.argv[4], "quality":"s16"}, voice)
Path(sys.argv[5]).write_text(json.dumps(result), encoding="utf-8")
"""
    started = time.perf_counter()
    proc = subprocess.Popen([sys.executable, "-c", worker, str(BRIDGE), str(bundle),
                             str(voice or ""), text, str(dest)], env=dict(os.environ, HF_HUB_OFFLINE="1"))
    peak = 0
    child = psutil.Process(proc.pid)
    while proc.poll() is None:
        try:
            peak = max(peak, child.memory_info().rss)
        except psutil.NoSuchProcess:
            break
        time.sleep(.01)
    if proc.wait():
        raise RuntimeError("CPU synthesis failed")
    elapsed = time.perf_counter() - started
    result = json.loads(dest.read_text(encoding="utf-8"))
    pcm = base64.b64decode(result["pcm"])
    duration = len(pcm) / (2 * result["rate"])
    print(f"{bundle.name} {len(text)} chars {'clone+encode' if voice else 'default'} "
          f"{elapsed:.3f}s for {duration:.2f}s audio, {duration/elapsed:.1f}x, peak {peak/2**20:.0f} MiB")
    return pcm


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit("Usage: benchmark_pokka.py MODEL_DIRECTORY [OTHER_MODEL_DIRECTORY]")
    print(platform.platform(), platform.processor(), f"{psutil.virtual_memory().total/2**30:.1f} GiB RAM")
    with tempfile.TemporaryDirectory() as directory:
        output = Path(directory) / "audio.json"
        sample = Path(directory) / "sample.wav"
        for path in map(Path, sys.argv[1:]):
            for voice in [None, sample]:
                for text in [SHORT, LONG]:
                    for _ in range(2):
                        pcm = trial(path, text, voice, output)
                        if not sample.exists():
                            with wave.open(str(sample), "wb") as wav:
                                wav.setparams((1, 2, 24000, 0, "NONE", ""))
                                wav.writeframes(pcm)
