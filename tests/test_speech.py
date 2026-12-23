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
