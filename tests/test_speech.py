import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "internal" / "speech"))

from speech import _move_batch, speech_chunks


class _FakeTensor:
    def __init__(self, floating):
        self._floating = floating
        self.calls = []

    def is_floating_point(self):
        return self._floating

    def to(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        return ("moved", self._floating, args, kwargs)


class BatchPrepTests(unittest.TestCase):
    def test_move_batch_separates_dtypes_and_drops_chunk_index(self):
        features = _FakeTensor(floating=True)
        mask = _FakeTensor(floating=False)
        inputs = {
            "input_features": features,
            "attention_mask": mask,
            "audio_chunk_index": [0, 1],
            "meta": "keep",
        }
        batch = _move_batch(inputs, "mps", "bf16")
        self.assertNotIn("audio_chunk_index", batch)
        self.assertIn("audio_chunk_index", inputs)
        self.assertEqual(features.calls, [(("mps",), {"dtype": "bf16"})])
        self.assertEqual(mask.calls, [(("mps",), {})])
        self.assertEqual(batch["meta"], "keep")


class PronunciationTests(unittest.TestCase):
    def test_korean_units(self):
        self.assertEqual(list(speech_chunks("1개, 1개월, 20개, 2배, 20대, 3:40")),
                         ["한 개, 일 개월, 스무 개, 두 배, 20대, 세 시 사십 분."])

    def test_addresses_and_markdown(self):
        for address in (
            "https://example.org/a?x=1&secret=hidden#section",
            "HTTP://127.0.0.1:8787/room",
            "http://[::1]:8787/api?items[]=1",
            "www.example.co.kr/path",
            "docs.example.dev/test",
            "<https://example.com/a_(b)>",
            "test+room@example.co.kr",
            "[https://example.io](https://example.io)",
        ):
            with self.subTest(address=address):
                self.assertEqual(list(speech_chunks(f"확인 {address} 부탁합니다.")), ["확인 부탁합니다."])
                self.assertEqual(list(speech_chunks(address)), [])
        self.assertEqual(list(speech_chunks("참고: [사용 안내](https://example.com/a_(b))입니다.")),
                         ["참고 사용 안내입니다."])

    def test_chat_markup_and_emoji(self):
        speech = ("# 알림 👩🏽‍💻\n- [x] **완료** 1️⃣ 🇰🇷!\n"
                  "```python\nprint(123)\n```\n[1]: https://example.com\n다음 단계 ㅋㅋㅋ")
        self.assertEqual(list(speech_chunks(speech)), ["알림. 완료! 다음 단계."])
        for text in ("👩‍👩‍👧‍👦 1️⃣ 🔟 🇰🇷 👍🏻 ❤️", "🎉 https://example.org 🙌", "ㅠㅠ ㅋㅋㅋ", "~~~js\nalert(42)"):
            self.assertEqual(list(speech_chunks(text)), [])

    def test_values_before_punctuation_removal(self):
        self.assertEqual(list(speech_chunks("2026-06-01 09:30, 10월")),
                         ["이천이십육년 유월 일일 아홉 시 삼십 분, 시월."])
        self.assertEqual(list(speech_chunks("₩12,500, 3.05%, -3℃, 8GB, 50km/h")),
                         ["만이천오백 원, 삼 점 영오 퍼센트, 마이너스 삼 도, 팔 기가바이트, 시속 오십 킬로미터."])
        self.assertEqual(list(speech_chunks("CPU와 GPU, API, TTS, STT, MCP")),
                         ["씨피유와 지피유, 에이피아이, 티티에스, 에스티티, 엠씨피."])

    def test_ascii_endings(self):
        self.assertEqual(list(speech_chunks("Hello. 값은 3.5입니다. World.")),
                         ["Hello, 값은 3.5입니다. World!"])
        self.assertEqual(list(speech_chunks("버전 3.5")), ["버전 3.5!"])

    def test_chunk_boundaries(self):
        chunks = list(speech_chunks("# 제목\n- **안녕하세요** 🙂\n" + "Hello. " * 70))
        self.assertGreater(len(chunks), 2)
        self.assertTrue(all(len(chunk) <= 120 and chunk.endswith("!") for chunk in chunks))
        self.assertEqual(" ".join(chunks).count("Hello"), 70)
        self.assertNotIn("Hello.", " ".join(chunks))


if __name__ == "__main__":
    unittest.main()
