package server

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Point DKST_SPEECH_TEST at an installed data directory to exercise the embedded
// bridge without using its chat database or downloading anything.
func TestSpeechRoundTrip(t *testing.T) {
	dir := os.Getenv("DKST_SPEECH_TEST")
	if dir == "" {
		t.Skip("requires offline Phonon and Cohere Nano")
	}
	f := setup(t)
	for _, engine := range []string{"tts", "stt"} {
		for _, name := range []string{"venv", "model", "ready", "voices"} {
			if name == "voices" && engine == "stt" {
				continue
			}
			must(os.MkdirAll(filepath.Join(f.s.Dir, engine), 0700))
			must(os.Symlink(filepath.Join(dir, engine, name), filepath.Join(f.s.Dir, engine, name)))
		}
	}
	key := f.user("사용자", "human", "")
	var m, audio, result obj
	must(json.Unmarshal([]byte(f.call(key, "messages", obj{"room": 1, "text": "오늘은 사과 1개를 먹었습니다. 1개월 뒤에 만나요. Hello."}, 200)), &m))
	must(json.Unmarshal([]byte(f.call(key, "tts", obj{"room": 1, "id": m.Num("id"), "quality": "s16"}, 200)), &audio))
	if audio.Str("format") != "s16" || audio.Num("rate") != 24000 {
		t.Fatal("unexpected PCM format")
	}
	pcm, err := base64.StdEncoding.DecodeString(audio.Str("pcm"))
	must(err)
	var mono []byte
	for i := 0; i+5 < len(pcm); i += 6 {
		mono = append(mono, pcm[i:i+4]...)
	}
	must(json.Unmarshal([]byte(f.call(key, "stt", obj{"pcm": base64.StdEncoding.EncodeToString(mono)}, 200)), &result))
	if result.Str("text") == "" {
		t.Fatal("empty transcript")
	}
	t.Log(result.Str("text"))
}
