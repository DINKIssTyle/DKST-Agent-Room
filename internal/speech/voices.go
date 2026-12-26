package speech

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dkst/room/internal/store"
)

const Example = "안녕하세요. 오늘 회의 내용을 정리해 드릴게요."

type voiceDraft struct {
	token   string
	data    []byte
	expires time.Time
}

type Voice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (m *Manager) VoiceFolder() string { return filepath.Join(m.dir, "custom_voices") }

var voiceID = regexp.MustCompile("^pokka-[a-f0-9]{32}$")

func (m *Manager) voicePath(id string) string {
	if !voiceID.MatchString(id) {
		return ""
	}
	dir := filepath.Join(m.VoiceFolder(), id)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return ""
	}
	file := filepath.Join(dir, "voice.npy")
	if fi, err := os.Lstat(file); err != nil || !fi.Mode().IsRegular() || fi.Size() > 65536 {
		return ""
	}
	return file
}

func (m *Manager) ValidVoice(id string) bool {
	return id == "" || id == "ko" || id == "ko-f" || m.voicePath(id) != ""
}

func (m *Manager) CustomVoices() []Voice {
	voices := []Voice{}
	entries, err := os.ReadDir(m.VoiceFolder())
	if err != nil && !os.IsNotExist(err) {
		m.recordLog("speech", "error", "음성 폴더 읽기 실패", err.Error())
	}
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || m.voicePath(id) == "" {
			continue
		}
		path := filepath.Join(m.VoiceFolder(), id, "name.txt")
		if fi, e := os.Lstat(path); e != nil || !fi.Mode().IsRegular() || fi.Size() > 160 {
			continue
		}
		name, e := os.ReadFile(path)
		if e == nil && len(name) > 0 {
			voices = append(voices, Voice{id, string(name)})
		}
	}
	sort.Slice(voices, func(i, j int) bool { return voices[i].Name < voices[j].Name })
	return voices
}

var koreanVoices = []Voice{{"ko", "한국어 기본"}, {"ko-f", "한국어 여성"}}

func (m *Manager) VoiceList() store.Obj {
	return store.Obj{"builtin": koreanVoices, "custom": m.CustomVoices(), "folder": m.VoiceFolder()}
}

// Keep one short-lived preview in memory. The client cannot supply a model file.
func (m *Manager) Preview(reference string) func() any {
	store.Require(len(reference) > 0 && len(reference) <= base64.StdEncoding.EncodedLen(8<<20), 400, "8MB 이하 음성 파일을 선택하세요.")
	run := m.Audio("tts", store.Obj{"text": Example, "reference": reference})
	return func() any {
		var out store.Obj
		store.Must(json.Unmarshal(run().(json.RawMessage), &out))
		data, err := base64.StdEncoding.DecodeString(out.Str("embedding"))
		store.Must(err)
		store.Require(len(data) > 0 && len(data) <= 65536, 502, "복제 데이터 오류")
		delete(out, "embedding")
		token := store.Token()
		m.mu.Lock()
		m.draft = voiceDraft{token, data, time.Now().Add(10 * time.Minute)}
		m.mu.Unlock()
		time.AfterFunc(10*time.Minute, func() { m.Discard(token) })
		out["draft"] = token
		return out
	}
}

func (m *Manager) Discard(token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.draft.token == token {
		m.draft = voiceDraft{}
	}
}

func (m *Manager) SaveVoice(token, name string) Voice {
	store.Require(name != "" && utf8.RuneCountInString(name) <= 40 && strings.IndexFunc(name, unicode.IsControl) < 0, 400, "음성 이름은 1~40자로 입력하세요.")
	m.mu.Lock()
	defer m.mu.Unlock()
	store.Require(token != "" && token == m.draft.token && time.Now().Before(m.draft.expires), 409, "다시 미리 듣기를 실행하세요.")
	for _, v := range append(m.CustomVoices(), koreanVoices...) {
		store.Require(!strings.EqualFold(v.Name, name), 409, "이미 사용 중인 음성 이름입니다.")
	}
	dir, err := os.MkdirTemp(m.VoiceFolder(), ".draft-")
	store.Must(err)
	defer os.RemoveAll(dir)
	store.Must(os.WriteFile(filepath.Join(dir, "voice.npy"), m.draft.data, 0600))
	store.Must(os.WriteFile(filepath.Join(dir, "name.txt"), []byte(name), 0600))
	id := "pokka-" + store.Token()[:32]
	store.Must(os.Rename(dir, filepath.Join(m.VoiceFolder(), id)))
	m.draft = voiceDraft{}
	return Voice{id, name}
}

func (m *Manager) DeleteVoice(id string) {
	file := m.voicePath(id)
	store.Require(file != "", 404, "저장한 음성을 찾을 수 없습니다.")
	store.Must(os.Remove(file))
	dir := filepath.Dir(file)
	// Leave any unrelated files placed here by the user intact.
	for _, path := range []string{filepath.Join(dir, "name.txt"), dir} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			m.recordLog("speech", "warn", "음성 폴더 정리 실패", err.Error())
		}
	}
}
