package speech

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"dkst/room/internal/store"
)

//go:embed speech.py
var bridge string

type Manager struct {
	dir    string
	logFn  func(category, level, summary, detail string)
	mu     sync.Mutex
	status map[string]string
	busy   map[string]bool
}

func New(dir string, logFn func(category, level, summary, detail string)) *Manager {
	return &Manager{dir: dir, logFn: logFn}
}

func (m *Manager) recordLog(category, level, summary, detail string) {
	if m.logFn != nil {
		m.logFn(category, level, summary, detail)
	}
}

func (m *Manager) Status() store.Obj {
	m.mu.Lock()
	defer m.mu.Unlock()
	status := store.Obj{}
	for _, engine := range []string{"tts", "stt"} {
		state := m.status[engine]
		if state == "" {
			if _, e := os.Stat(filepath.Join(m.dir, engine, "ready")); e == nil {
				state = "ready"
				if engine == "stt" {
					if _, err := os.Stat(filepath.Join(m.dir, engine, "model", "silero_vad.onnx")); os.IsNotExist(err) {
						state = "update"
					}
				}
			} else {
				state = "missing"
			}
		}
		status[engine] = state
	}
	return status
}

func PythonAt(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "venv", "Scripts", "python.exe")
	}
	return filepath.Join(dir, "venv", "bin", "python")
}

func (m *Manager) Install(engine, hf string) {
	store.Require(engine == "tts" || engine == "stt", 400, "엔진 오류")
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status == nil {
		m.status = map[string]string{}
	}
	store.Require(m.status[engine] != "installing", 409, "설치 중입니다")
	m.status[engine] = "installing"
	go func() {
		result := "ready"
		defer func() { m.mu.Lock(); m.status[engine] = result; m.mu.Unlock() }()
		dir := filepath.Join(m.dir, engine)
		if err := os.MkdirAll(dir, 0700); err != nil {
			result = "폴더 생성 실패"
			m.recordLog("speech", "error", strings.ToUpper(engine)+" 폴더 생성 실패", err.Error())
			return
		}
		uv, e := exec.LookPath("uv")
		if e != nil {
			home, _ := os.UserHomeDir()
			uv = filepath.Join(home, ".local", "bin", "uv")
			if runtime.GOOS == "windows" {
				uv += ".exe"
			}
			if _, e = os.Stat(uv); e != nil {
				result = "uv를 먼저 설치하세요"
				m.recordLog("speech", "error", strings.ToUpper(engine)+" 설치 실패: uv 없음", e.Error())
				return
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		py := PythonAt(dir)
		deps := []string{"ptts==0.8.5", "numpy", "huggingface_hub"}
		if engine == "stt" {
			deps = []string{"transformers[audio]==5.27.0", "torch>=2.4,<3", "numpy>=1.26,<3", "onnxruntime>=1.20,<2"}
		}
		for _, args := range [][]string{{uv, "venv", "--allow-existing", "--python", "3.12", filepath.Join(dir, "venv")}, append([]string{uv, "pip", "install", "--python", py}, deps...), {py, "-c", bridge, engine, "install", dir, ""}} {
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Env = append(os.Environ(), "HF_HUB_DISABLE_PROGRESS_BARS=1")
			if args[0] == py && hf != "" {
				cmd.Env = append(cmd.Env, "HF_TOKEN="+hf)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				tail := string(out[max(0, len(out)-2000):])
				cmdDesc := strings.Join(args, " ")
				if args[0] == py && len(args) >= 3 {
					cmdDesc = args[0] + " -c <speech.py> " + strings.Join(args[3:], " ")
				}
				m.recordLog("speech", "error", strings.ToUpper(engine)+" 설치 실패", fmt.Sprintf("cmd=%s\nerr=%v\n%s", cmdDesc, err, tail))
				result = "설치 실패 · 네트워크, 디스크 공간, 모델 접근 권한을 확인하세요."
				if strings.Contains(string(out), "401") || strings.Contains(string(out), "403") {
					result = "모델 접근 승인과 Hugging Face 토큰을 확인하세요."
				}
				return
			}
		}
		if e = os.WriteFile(filepath.Join(dir, "ready"), []byte("1"), 0600); e != nil {
			result = e.Error()
			m.recordLog("speech", "error", strings.ToUpper(engine)+" 설치 완료 표시 실패", e.Error())
		}
	}()
}

func (m *Manager) Audio(engine string, in store.Obj) func() any {
	state := m.Status()[engine]
	store.Require(state == "ready" || state == "update", 503, "음성 엔진을 관리창에서 설치하세요")
	store.Require(len(in.Str("pcm")) <= 3000000 && len(in.Str("text")) <= 6000, 400, "음성이 너무 깁니다")
	return func() any {
		m.mu.Lock()
		if m.busy == nil {
			m.busy = make(map[string]bool)
		}
		busy := m.busy[engine]
		m.busy[engine] = true
		m.mu.Unlock()
		store.Require(!busy, 429, "음성 엔진 사용 중")
		defer func() { m.mu.Lock(); delete(m.busy, engine); m.mu.Unlock() }()
		dir := filepath.Join(m.dir, engine)
		f, e := os.CreateTemp(dir, "speech-")
		store.Must(e)
		f.Close()
		defer os.Remove(f.Name())
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, PythonAt(dir), "-c", bridge, engine, "run", dir, f.Name())
		if engine == "tts" {
			_, files := m.CustomVoices()
			name := in.Str("voice")
			if file := files[name]; file != "" {
				in["voice_file"] = file
			} else {
				store.Require(name == "" || name == "default" || slices.Contains(builtInVoices, name), 404, "추가 음성 파일을 찾을 수 없습니다.")
			}
		}
		cmd.Stdin = strings.NewReader(store.Pack(in))
		cmd.Env = append(os.Environ(), "HF_HUB_OFFLINE=1", "PYTHONUTF8=1")
		if out, e := cmd.CombinedOutput(); e != nil {
			tail := string(out[max(0, len(out)-2000):])
			log.Printf("voice: %s", out[max(0, len(out)-400):])
			m.recordLog("speech", "error", strings.ToUpper(engine)+" 실행 실패", fmt.Sprintf("engine=%s err=%v\n%s", engine, e, tail))
			panic(store.Failure{Code: 502, Msg: "음성 처리 실패"})
		}
		data, e := os.ReadFile(f.Name())
		store.Must(e)
		return json.RawMessage(data)
	}
}

var builtInVoices = []string{"Yerin", "Mijin", "Hyesun", "Hyunwoo", "Jinwoo", "Kyungmin"}

func (m *Manager) VoiceFolder() string {
	return filepath.Join(m.dir, "tts", "custom")
}

// Resolve only regular files discovered in the local voice directory.
// Never interpret the stored display name as a filesystem path.
func (m *Manager) CustomVoices() ([]string, map[string]string) {
	names := []string{}
	files := map[string]string{}
	entries, err := os.ReadDir(m.VoiceFolder())
	if err != nil && !os.IsNotExist(err) {
		log.Printf("추가 음성 폴더 읽기 실패: %v", err)
		m.recordLog("speech", "error", "추가 음성 폴더 읽기 실패", err.Error())
	}
	for _, entry := range entries {
		file := entry.Name()
		ext := filepath.Ext(file)
		if strings.HasPrefix(file, ".") || !strings.EqualFold(ext, ".safetensors") || !entry.Type().IsRegular() {
			continue
		}
		name := strings.TrimSuffix(file, ext)
		if strings.TrimSpace(name) == "" || files[name] != "" {
			continue
		}
		files[name] = filepath.Join(m.VoiceFolder(), file)
		names = append(names, name)
	}
	return names, files
}

func (m *Manager) VoiceList() store.Obj {
	custom, files := m.CustomVoices()
	builtins := []string{}
	for _, name := range builtInVoices {
		if files[name] == "" {
			builtins = append(builtins, name)
		}
	}
	return store.Obj{"custom": custom, "builtin": builtins, "folder": m.VoiceFolder()}
}
