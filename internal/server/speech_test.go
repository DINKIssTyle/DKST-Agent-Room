package server

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"dkst/room/internal/speech"
)

// Point DKST_SPEECH_TEST at an installed data directory to exercise the embedded
// bridge without using its chat database or downloading anything.
func TestSpeechRoundTrip(t *testing.T) {
	dir := os.Getenv("DKST_SPEECH_TEST")
	if dir == "" {
		t.Skip("requires offline Pokka Mini and Cohere Nano")
	}
	f := setup(t)
	for _, engine := range []string{"pokka", "stt"} {
		for _, name := range []string{"venv", "model", "ready"} {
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

// DKST_POKKA_TEST points to an isolated or installed app data directory.
// Only the engine is linked. Voice files and all database writes stay in TempDir.
func TestPokkaClone(t *testing.T) {
	dir := os.Getenv("DKST_POKKA_TEST")
	if dir == "" {
		t.Skip("requires installed Pokka Mini")
	}
	f := setup(t)
	must(os.Symlink(filepath.Join(dir, "pokka"), filepath.Join(f.s.Dir, "pokka")))
	key := f.user("사용자", "human", "")
	f.call(key, "voice-preview", obj{"room": 1}, 404)
	var silent, skipped obj
	must(json.Unmarshal([]byte(f.call(key, "messages", obj{"room": 1, "text": "https://example.org/?a=1 👩‍💻 1️⃣"}, 200)), &silent))
	must(json.Unmarshal([]byte(f.call(key, "tts", obj{"room": 1, "id": silent.Num("id")}, 200)), &skipped))
	if skipped["skipped"] != true || skipped.Str("pcm") != "" {
		t.Fatal("URL-only message triggered synthesis")
	}
	var example obj
	must(json.Unmarshal([]byte(f.call("admin", "voice-example", obj{"voice": "ko"}, 200)), &example))
	pcm, e := base64.StdEncoding.DecodeString(example.Str("pcm"))
	must(e)
	if len(pcm) < 96000 || example.Num("rate") != 24000 {
		t.Fatal("invalid example")
	}
	// A synthetic float WAV lets the integration test run without personal recordings.
	wav := new(bytes.Buffer)
	wav.WriteString("RIFF")
	write := func(v any) { must(binary.Write(wav, binary.LittleEndian, v)) }
	write(uint32(36 + len(pcm)))
	wav.WriteString("WAVEfmt ")
	write(uint32(16))
	write(uint16(3))
	write(uint16(1))
	write(uint32(24000))
	write(uint32(96000))
	write(uint16(4))
	write(uint16(32))
	wav.WriteString("data")
	write(uint32(len(pcm)))
	wav.Write(pcm)
	input := obj{"reference": base64.StdEncoding.EncodeToString(wav.Bytes())}
	var prev, v obj
	f.call("admin", "voice-preview", obj{"reference": "bm90IGF1ZGlv"}, 400)
	must(json.Unmarshal([]byte(f.call("admin", "voice-preview", input, 200)), &prev))
	f.call("admin", "voice-discard", obj{"draft": prev.Str("draft")}, 200)
	f.call("admin", "voice-save", obj{"draft": prev.Str("draft"), "name": "취소"}, 409)
	for _, name := range []string{"하늘", "봄날"} {
		must(json.Unmarshal([]byte(f.call("admin", "voice-preview", input, 200)), &prev))
		if prev.Str("embedding") != "" || prev.Str("pcm") == "" || prev.Str("draft") == "" {
			t.Fatal("invalid preview")
		}
		if name == "봄날" {
			f.call("admin", "voice-save", obj{"draft": prev.Str("draft"), "name": "하늘"}, 409)
		}
		data := obj{"draft": prev.Str("draft"), "name": name}
		must(json.Unmarshal([]byte(f.call("admin", "voice-save", data, 200)), &v))
		f.call("admin", "voice-save", data, 409)
		f.call("admin", "user", obj{"kind": "rest", "voice": v.Str("id"), "name": name}, 200)
	}
	if len(f.s.Speech.CustomVoices()) != 2 {
		t.Fatal("missing voices")
	}
	fresh := speech.New(f.s.Dir, nil)
	for _, voice := range fresh.CustomVoices() {
		var audio obj
		must(json.Unmarshal(fresh.Audio("tts", obj{"text": "저장한 음성입니다.", "voice": voice.ID, "quality": "s16"})().(json.RawMessage), &audio))
		if audio.Str("format") != "s16" || audio.Str("pcm") == "" {
			t.Fatal("empty clone")
		}
	}
	res, err := f.s.DB.Exec("insert into messages(room,uid,text,image) select 1,id,?,0 from users where name=?", "실제 대화 메시지입니다.", "하늘")
	must(err)
	mid, err := res.LastInsertId()
	must(err)
	var messageAudio obj
	must(json.Unmarshal([]byte(f.call(key, "tts", obj{"id": mid, "room": 1, "quality": "mulaw"}, 200)), &messageAudio))
	if messageAudio.Str("format") != "mulaw" || messageAudio.Str("pcm") == "" {
		t.Fatal("message playback failed")
	}
	if os.Getenv("DKST_TEST_UI") != "" {
		admin := httptest.NewServer(f.s.Desktop())
		defer admin.Close()
		cmd := exec.Command("node", "tests/voices.cjs", admin.URL)
		cmd.Dir = repoRoot
		cmd.Stdin = bytes.NewReader(wav.Bytes())
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("%v: %s", e, out)
		}
	}
}

// Opt in to a clean install (network and uv required) with disposable legacy data.
func TestPokkaInstall(t *testing.T) {
	if os.Getenv("DKST_POKKA_INSTALL") == "" {
		t.Skip("downloads Pokka Mini")
	}
	f := setup(t)
	old := filepath.Join(f.s.Dir, "tts", "custom", "old.safetensors")
	must(os.MkdirAll(filepath.Dir(old), 0700))
	must(os.WriteFile(old, []byte("old"), 0600))
	install := func() string {
		f.call("admin", "install", obj{"engine": "tts"}, 200)
		until := time.Now().Add(5 * time.Minute)
		for time.Now().Before(until) {
			status := f.s.Speech.Status().Str("tts")
			if status != "installing" {
				return status
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatal("install timeout")
		return ""
	}
	t.Run("missing uv", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("HOME", t.TempDir())
		t.Setenv("USERPROFILE", t.TempDir())
		if status := install(); status == "ready" {
			t.Fatal(status)
		}
		if _, err := os.Stat(old); err != nil {
			t.Fatal(err)
		}
	})
	if status := install(); status != "ready" {
		t.Fatal(status)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("legacy voice still present")
	}
	f.call("admin", "voice-example", obj{"voice": "ko-f"}, 200)
}
