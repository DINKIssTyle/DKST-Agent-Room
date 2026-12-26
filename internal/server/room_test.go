package server

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	*testing.T
	s *server
}

func setup(t *testing.T) fixture {
	s := openServer(t.TempDir())
	t.Cleanup(func() { s.Stop(); close(s.done); s.DB.Close() })
	return fixture{t, s}
}
func (f fixture) call(key, path string, data obj, code int) string {
	f.Helper()
	method := "GET"
	if data != nil {
		method = "POST"
	}
	h := f.s.Public()
	base := "/api/v1/"
	if key == "admin" {
		h = f.s.Desktop()
		base = "/manage/"
	}
	r := httptest.NewRequest(method, base+path, strings.NewReader(pack(data)))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Room-Admin", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != code {
		f.Fatalf("%s got %d expected %d: %.250s", path, w.Code, code, w.Body.String())
	}
	return w.Body.String()
}
func (f fixture) user(name, kind, url string) string {
	var u, k obj
	must(json.Unmarshal([]byte(f.call("admin", "user", obj{"name": name, "kind": kind, "url": url, "model": "example", "history": 5, "budget": 2048}, 200)), &u))
	must(json.Unmarshal([]byte(f.call("admin", "issue", u, 200)), &k))
	return k.Str("key")
}
func TestRoom(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	a := f.user("닷", "rest", "")
	b := f.user("뮤즈", "rest", "")
	f.call("wrong", "me", nil, 401)
	f.call(h, "messages", obj{"room": 1, "text": "@닷 하이"}, 200)
	if f.call(b, "events", nil, 200) != "[]\n" || !strings.Contains(f.call(a, "events", nil, 200), "하이") {
		t.Fatal("mention")
	}
	f.call(b, "messages", obj{"room": 1, "text": "x", "request": 1}, 409)
	f.call(a, "messages", obj{"room": 1, "text": "y", "request": 1}, 200)
	f.call(a, "messages", obj{"room": 1, "text": "y", "request": 1}, 409)
	f.call(a, "posts", obj{"board": 1, "title": "x", "text": "y"}, 403)
	f.call(h, "posts", obj{"board": 1, "title": "x", "text": "y"}, 200)
	f.call(a, "posts?board=1", nil, 200)
	d := obj{"room": 1, "agents": []int{2, 3}, "topic": "test", "cap": 2}
	f.call(h, "discussion", d, 200)
	var discState obj
	must(json.Unmarshal([]byte(f.call(h, "discussion?room=1", nil, 200)), &discState))
	var order []int
	must(json.Unmarshal([]byte(discState.Str("agents")), &order))
	keys := map[int]string{2: a, 3: b}
	f.call(keys[order[0]], "messages", obj{"room": 1, "request": 2, "text": "1"}, 200)
	f.call(keys[order[1]], "messages", obj{"room": 1, "request": 3, "text": "2"}, 200)
	if !strings.Contains(f.call(h, "discussion?room=1", nil, 200), `"active":0`) {
		t.Fatal("limit")
	}
	f.call(h, "discussion", d, 200)
	f.call(h, "discussion", obj{"room": 1, "stop": true}, 200)
	f.call(a, "messages", obj{"room": 1, "request": 4, "text": "late"}, 409)
	image, _ := readAsset("web/icon-192.png")
	f.call(h, "images", obj{"room": 1, "data": base64.StdEncoding.EncodeToString(image)}, 200)
	f.call(a, "images?room=1&id=1", nil, 200)
	f.call("admin", "room", obj{"id": 1, "name": "라운지", "members": []int{1, 3}}, 200)
	f.call(a, "images?room=1&id=1", nil, 403)
	f.call(a, "messages?room=1", nil, 403)
	f.call(a, "posts?board=2", nil, 403)
	f.call("admin", "revoke", obj{"id": 2}, 200)
	f.call(a, "me", nil, 401)
	f.call("admin", "listen", obj{"addr": "0.0.0.0:12345"}, 400)
}
func TestOutbound(t *testing.T) {
	f := setup(t)
	h := f.user("사용자", "human", "")
	var seen string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body obj
		json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == "/v1/chat/completions" {
			if body.Str("model") != "example" {
				t.Error("model missing")
			}
			w.Write([]byte(`{"choices":[{"message":{"content":"답변 완료"}}]}`))
		} else {
			seen = body.Str("text")
		}
	}))
	defer mock.Close()
	f.user("모델", "model", mock.URL+"/v1")
	hook := f.user("웹훅", "webhook", mock.URL)
	f.call(h, "messages", obj{"room": 1, "text": "@전체 테스트"}, 200)
	for i := 1; i <= 2; i++ {
		j := f.s.Transaction(func(t tx) any {
			t.Run("update jobs set state='sending' where id=?", i)
			return t.One("select * from jobs where id=?", i)
		}).(obj)
		f.s.Room.Deliver(j)
	}
	if !strings.Contains(f.call(h, "messages?room=1", nil, 200), "답변 완료") || seen != "@전체 테스트" {
		t.Fatal("outbound")
	}
	f.call(hook, "messages", obj{"room": 1, "request": 2, "text": "received"}, 200)
}
func TestLocalBrowser(t *testing.T) {
	if os.Getenv("DKST_TEST_UI") == "" {
		t.Skip()
	}
	for _, prefix := range []string{"", "/agent-room"} {
		t.Run("web"+prefix, func(t *testing.T) {
			f := setup(t)
			fixtureVoice(f)
			f.s.WriteClipboard = func(text string) bool { return strings.HasPrefix(text, "room_") }
			admin := httptest.NewServer(f.s.Desktop())
			defer admin.Close()
			mux := http.NewServeMux()
			mux.Handle(prefix+"/", http.StripPrefix(prefix, f.s.Public()))
			web := httptest.NewServer(mux)
			defer web.Close()
			cmd := exec.Command("node", "tests/browser.cjs", admin.URL, web.URL+prefix)
			cmd.Dir = repoRoot
			if out, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("browser %v %s", e, out)
			}
		})
	}
}

func TestHTTPS(t *testing.T) {
	f := setup(t)
	example := httptest.NewTLSServer(http.NotFoundHandler())
	defer example.Close()
	cert := example.TLS.Certificates[0]
	der, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	must(err)
	dir := t.TempDir()
	must(os.WriteFile(dir+"/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600))
	must(os.WriteFile(dir+"/key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600))
	f.call("admin", "listen", obj{"addr": "127.0.0.1:0", "cert": dir + "/cert.pem", "keyfile": dir + "/key.pem"}, 200)
	for path, want := range map[string]int{"/": 200, "/AGENT.md": 200, "/manage/state": 404, "/api/v1/me": 401} {
		r, e := example.Client().Get(f.s.status + path)
		must(e)
		r.Body.Close()
		if r.StatusCode != want {
			t.Errorf("%s returned %d", path, r.StatusCode)
		}
	}
}

func TestRemoveParticipant(t *testing.T) {
	f := setup(t)
	h := f.user("사람", "human", "")
	a := f.user("닷", "rest", "")
	b := f.user("뮤즈", "webhook", "https://example.org")
	f.call(h, "messages", obj{"room": 1, "text": "@뮤즈 질문"}, 200)
	f.call(b, "messages", obj{"room": 1, "request": 1, "text": "과거 답변"}, 200)
	f.call(b, "posts", obj{"board": 2, "title": "기록", "text": "내용"}, 200)
	f.call(h, "discussion", obj{"room": 1, "agents": []int{2, 3}, "topic": "토론", "cap": 3}, 200)
	f.call("admin", "delete-user", obj{"id": 3}, 200)
	f.call(b, "me", nil, 401)
	f.call("admin", "issue", obj{"id": 3}, 404)
	f.call("admin", "delete-user", obj{"id": 3}, 404)
	if strings.Contains(f.call("admin", "state", obj{}, 200), "뮤즈") || f.call(a, "events", nil, 200) != "[]\n" {
		t.Fatal("stale user or event", f.call("admin", "state", obj{}, 200), f.call(a, "events", nil, 200))
	}
	f.user("뮤즈", "rest", "")
	for _, path := range []string{"posts?board=2", "messages?room=1"} {
		if !strings.Contains(f.call(h, path, nil, 200), "뮤즈 (삭제됨 #3)") {
			t.Fatal("original author missing")
		}
	}
	f.call("admin", "delete-user", obj{"id": 1}, 200)
	f.call(h, "rooms", nil, 401)
	f.call("admin", "choose-file", obj{"field": "unknown"}, 400)
}

func TestKeyLifecycle(t *testing.T) {
	f := setup(t)
	original := f.user("키테스트", "rest", "")
	id := obj{"id": 1}
	var copied string
	f.s.WriteClipboard = func(text string) bool { copied = text; return true }
	copyCurrent := func(expected string) {
		copied = ""
		res := f.call("admin", "copy-key", id, 200)
		if copied != expected || strings.Contains(res, expected) || strings.Contains(f.call("admin", "state", obj{}, 200), expected) {
			t.Fatal("clipboard mismatch or leaked key")
		}
	}
	copyCurrent(original)
	f.call(original, "me", nil, 200)
	f.s.Transaction(func(tx tx) any { tx.Run("delete from key_copies"); return nil })
	f.call("admin", "copy-key", id, 400)
	f.call("admin", "copy-key", obj{"id": 1, "original": "invalid"}, 400)
	f.call("admin", "copy-key", obj{"id": 1, "original": original}, 200)
	copyCurrent(original)
	var result obj
	must(json.Unmarshal([]byte(f.call("admin", "issue", id, 200)), &result))
	next := result.Str("key")
	f.call(original, "me", nil, 401)
	f.call(next, "me", nil, 200)
	copyCurrent(next)
	// A restarted server must be able to read the encrypted copy.
	must(f.s.DB.Close())
	reopened := openServer(f.s.Dir)
	f.s.DB = reopened.DB
	copyCurrent(next)
	f.call("admin", "revoke", id, 200)
	f.call(next, "me", nil, 401)
	f.call("admin", "copy-key", id, 404)
	f.call("admin", "issue", id, 200)
	f.call("admin", "delete-user", id, 200)
	f.call("admin", "copy-key", id, 404)
	if f.s.Transaction(func(tx tx) any { return tx.One("select count(*) as n from key_copies").Num("n") }).(int) != 0 {
		t.Fatal("retained key copy")
	}
}

func TestProxySettings(t *testing.T) {
	f := setup(t)
	c := obj{"addr": "127.0.0.1:0", "proxy": "1", "cert": "unused.pem"}
	for _, bad := range []string{"", "http://example.org", "https://a/b?x", "https://a/../b", "https://a/api/v1", "https://a@b"} {
		c["public_url"] = bad
		f.call("admin", "listen", c, 400)
	}
	c["public_url"] = "https://chat.example.com/agent-room/"
	c["addr"] = "0.0.0.0:0"
	f.call("admin", "listen", c, 400)
	c["addr"] = "127.0.0.1:0"
	f.call("admin", "listen", c, 200)
	f.s.Stop()
	reopened := openServer(f.s.Dir)
	defer reopened.DB.Close()
	defer reopened.Stop()
	config := reopened.Transaction(func(t tx) any { return t.One("select * from config") }).(obj)
	if config.Str("public_url") != "https://chat.example.com/agent-room" || config.Str("cert") != "unused.pem" {
		t.Fatal(config)
	}
	if err := reopened.Serve(config); err != nil || !strings.HasPrefix(reopened.status, "http://127.0.0.1:") {
		t.Fatal(err, reopened.status)
	}
}

func TestRemoteProxy(t *testing.T) {
	f := setup(t)
	cfg := obj{"addr": "0.0.0.0:0", "proxy": "1", "public_url": "https://chat.example.com/agent-room", "proxy_ip": "192.168.0.4"}
	f.call("admin", "listen", cfg, 200)
	defer f.s.Stop()
	if f.s.Transaction(func(t tx) any { return t.One("select proxy_ip from config").Str("proxy_ip") }) != "192.168.0.4" {
		t.Fatal("missing proxy IP")
	}
	for peer, want := range map[string]int{"192.168.0.4:1234": 401, "192.168.0.5:1234": 403, "127.0.0.1:1234": 403, "[::ffff:192.168.0.4]:1111": 401} {
		r := httptest.NewRequest("GET", "/api/v1/me", nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-For", "192.168.0.4")
		w := httptest.NewRecorder()
		f.s.httpd.Handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: got %d", peer, w.Code)
		}
	}
	for _, host := range []string{"192.168.0.5", "10.0.0.1", "172.16.0.1", "fd01::1"} {
		if _, err := proxyHandler(host, "192.168.0.4", f.s.Public()); err != nil {
			t.Error(err)
		}
	}
	for _, bad := range []string{"0.0.0.0", "example.org", "192.168.0.0/24", "203.0.113.1"} {
		cfg["proxy_ip"] = bad
		f.call("admin", "listen", cfg, 400)
	}
}

func TestExpiredReply(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	a := f.user("닷", "rest", "")
	f.call(h, "messages", obj{"room": 1, "text": "@닷 확인"}, 200)
	f.s.Transaction(func(t tx) any { t.Run("update jobs set created=unixepoch()-300"); return nil })
	if f.call(a, "events", nil, 200) != "[]\n" {
		t.Fatal("expired event")
	}
	f.call(a, "messages", obj{"room": 1, "text": "late", "request": 1}, 409)
}

func fixtureVoice(f fixture) string {
	id := "pokka-" + strings.Repeat("a", 32)
	dir := filepath.Join(f.s.Speech.VoiceFolder(), id)
	must(os.MkdirAll(dir, 0700))
	must(os.WriteFile(filepath.Join(dir, "voice.npy"), []byte("fixture"), 0600))
	must(os.WriteFile(filepath.Join(dir, "name.txt"), []byte("테스트 음성.01"), 0600))
	return id
}

func TestCustomVoices(t *testing.T) {
	f := setup(t)
	id := fixtureVoice(f)
	if !strings.Contains(f.call("admin", "voices", obj{}, 200), "테스트 음성.01") {
		t.Fatal("missing voice")
	}
	f.call("admin", "voice-delete", obj{"voice": "../", "users": []obj{}}, 404)
	f.call("admin", "voice-save", obj{"name": "invalid", "draft": "fake"}, 409)
	f.call("admin", "voice-preview", obj{"reference": "x"}, 503)
	f.call("admin", "user", obj{"name": "기획", "kind": "rest", "voice": id}, 200)
	f.call("admin", "user", obj{"name": "디자인", "kind": "rest", "voice": "ko-f"}, 200)
	f.call("admin", "voice-delete", obj{"voice": id, "users": []obj{}}, 409)
	var users []obj
	must(json.Unmarshal([]byte(f.call("admin", "voice-users", obj{"voice": id}, 200)), &users))
	if len(users) != 1 || users[0].Str("name") != "기획" {
		t.Fatal(users)
	}
	f.call("admin", "voice-delete", obj{"voice": id, "users": users}, 200)
	if f.s.Speech.ValidVoice(id) {
		t.Fatal("deleted voice still present")
	}
	f.s.Transaction(func(tr tx) any {
		if tr.One("select voice from users where name='기획'").Str("voice") != "" || tr.One("select voice from users where name='디자인'").Str("voice") != "ko-f" {
			t.Fatal("wrong fallback")
		}
		return nil
	})
	f.call("admin", "open-folder", obj{"folder": "unexpected"}, 400)
}

func TestRetirePhonon(t *testing.T) {
	f := setup(t)
	old := filepath.Join(f.s.Dir, "tts")
	for _, path := range []string{"ready", "custom/old.SAFETENSORS", "custom/original.wav", "model/model.q8.gguf", "voices/voices/id.safetensors", "venv/pyvenv.cfg"} {
		p := filepath.Join(old, path)
		must(os.MkdirAll(filepath.Dir(p), 0700))
		must(os.WriteFile(p, []byte("test"), 0600))
	}
	if f.s.Speech.Status().Str("tts") != "missing" {
		t.Fatal("old installation marked ready")
	}
	f.user("닷", "rest", "")
	_, e := f.s.DB.Exec("update users set voice='Yerin'")
	must(e)
	must(f.s.retirePhonon())
	for _, path := range []string{"ready", "custom/old.SAFETENSORS", "model/model.q8.gguf", "voices/voices/id.safetensors", "venv"} {
		if _, err := os.Stat(filepath.Join(old, path)); !os.IsNotExist(err) {
			t.Fatal(path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(old, "custom", "original.wav")); err != nil {
		t.Fatal(err)
	}
	var voice string
	must(f.s.DB.QueryRow("select voice from users where name='닷'").Scan(&voice))
	if voice != "" {
		t.Fatal(voice)
	}
	id := fixtureVoice(f)
	_, e = f.s.DB.Exec("update users set voice=? where name='닷'", id)
	must(e)
	must(f.s.retirePhonon())
	must(f.s.DB.QueryRow("select voice from users where name='닷'").Scan(&voice))
	if voice != id || !f.s.Speech.ValidVoice(id) {
		t.Fatal("repeated migration dropped voice")
	}
}

func TestBroadcastRequests(t *testing.T) {
	f := setup(t)
	h := f.user("사용자", "human", "")
	muse := f.user("튜즈데이", "rest", "")
	dot := f.user("닷", "mcp", "")
	inactive := f.user("정지", "rest", "")
	other := f.user("다른방", "rest", "")
	f.call("admin", "revoke", obj{"id": 4}, 200)
	f.call("admin", "room", obj{"id": 1, "name": "라운지", "members": []int{1, 2, 3, 4}}, 200)
	pending := func(key string) []obj {
		var v []obj
		must(json.Unmarshal([]byte(f.call(key, "events", nil, 200)), &v))
		return v
	}
	for _, tc := range []struct {
		text                 string
		muse, dot, broadcast bool
	}{
		{"안녕하세요", false, false, false},
		{"@전체 테스트", true, true, true},
		{"@ 전체 테스트", true, true, true},
		{"@닷 @전체 @닷", true, true, true},
		{"@튜즈데이 @튜즈데이", true, false, false},
		{"@닷", false, true, false},
		{"@없는이름", false, false, false},
		{"@ 전체회의", false, false, false},
	} {
		f.call(h, "messages", obj{"room": 1, "text": tc.text}, 200)
		for _, a := range []struct {
			key  string
			want bool
		}{{muse, tc.muse}, {dot, tc.dot}, {other, false}, {h, false}} {
			jobs := pending(a.key)
			if len(jobs) > 1 || (len(jobs) == 1) != a.want {
				t.Fatalf("%s unexpected requests %v", tc.text, jobs)
			}
			if a.want {
				if jobs[0].Flag("broadcast") != tc.broadcast {
					t.Fatal(tc.text)
				}
				reply := obj{"room": 1, "text": "@전체 확인", "request": jobs[0].Num("id")}
				f.call(a.key, "messages", reply, 200)
				f.call(a.key, "messages", reply, 409)
			}
		}
		if len(pending(muse))+len(pending(dot)) != 0 {
			t.Fatal("recursive broadcast")
		}
	}
	f.call(inactive, "events", nil, 401)
	var n int
	must(f.s.DB.QueryRow("select count(*) from jobs where uid=4").Scan(&n))
	if n != 0 {
		t.Fatal("inactive agent received a job")
	}
}

func TestParticipantSetup(t *testing.T) {
	f := setup(t)
	owner := f.user("소유자", "human", "")
	f.call("admin", "user", obj{"name": "피클", "kind": "mcp", "app": "pickle"}, 400)
	var agent, issued obj
	must(json.Unmarshal([]byte(f.call("admin", "user", obj{"name": "피클", "kind": "rest", "app": "pickle"}, 200)), &agent))
	must(json.Unmarshal([]byte(f.call("admin", "issue", agent, 200)), &issued))
	key := issued.Str("key")
	check := func(app string, contacted, replied bool) {
		t.Helper()
		var state struct{ Users []obj }
		must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &state))
		u := state.Users[1]
		if u.Str("app") != app || u.Flag("contacted") != contacted || u.Flag("replied") != replied {
			t.Fatal("unexpected setup", u)
		}
	}
	check("pickle", false, false)
	f.call(key, "me", nil, 200)
	check("pickle", true, false)
	f.call(key, "messages", obj{"room": 1, "request": 1, "text": "no job"}, 409)
	check("pickle", true, false)
	f.call(owner, "messages", obj{"room": 1, "text": "@피클 안녕"}, 200)
	f.call(key, "messages", obj{"room": 1, "request": 1, "text": "안녕"}, 200)
	check("pickle", true, true)
	f.call("admin", "issue", agent, 200)
	check("pickle", false, false)
	f.call("admin", "user", obj{"id": agent.Num("id"), "name": "피클", "kind": "mcp"}, 200)
	check("", false, false)
}

func TestLeaderPersistence(t *testing.T) {
	f := setup(t)
	var hRes, aRes, hk, ak obj
	must(json.Unmarshal([]byte(f.call("admin", "user", obj{"name": "사람", "kind": "human", "leader": true}, 200)), &hRes))
	must(json.Unmarshal([]byte(f.call("admin", "issue", hRes, 200)), &hk))
	must(json.Unmarshal([]byte(f.call("admin", "user", obj{"name": "팀장", "kind": "rest", "leader": true}, 200)), &aRes))
	must(json.Unmarshal([]byte(f.call("admin", "issue", aRes, 200)), &ak))
	hKey, aKey := hk.Str("key"), ak.Str("key")

	var state struct{ Users []obj }
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &state))
	if state.Users[0].Flag("leader") || !state.Users[1].Flag("leader") {
		t.Fatalf("unexpected leader flags in state: %v", state.Users)
	}
	var me obj
	must(json.Unmarshal([]byte(f.call(aKey, "me", nil, 200)), &me))
	if !me.Flag("leader") {
		t.Fatalf("GET me missing leader: %v", me)
	}
	var members []obj
	must(json.Unmarshal([]byte(f.call(hKey, "members?room=1", nil, 200)), &members))
	foundLeader := false
	for _, m := range members {
		if m.Str("name") == "팀장" && m.Flag("leader") {
			foundLeader = true
		}
	}
	if !foundLeader {
		t.Fatalf("GET members missing leader: %v", members)
	}
	f.call(hKey, "messages", obj{"room": 1, "text": "@팀장 보고"}, 200)
	var evs []obj
	must(json.Unmarshal([]byte(f.call(aKey, "events", nil, 200)), &evs))
	f.call(aKey, "messages", obj{"room": 1, "request": evs[0].Num("id"), "text": "확인"}, 200)
	var msgs []obj
	must(json.Unmarshal([]byte(f.call(hKey, "messages?room=1", nil, 200)), &msgs))
	if !msgs[len(msgs)-1].Flag("leader") {
		t.Fatalf("timeline missing leader: %v", msgs[len(msgs)-1])
	}
	f.call(aKey, "posts", obj{"board": 2, "title": "공지", "text": "내용"}, 200)
	var posts []obj
	must(json.Unmarshal([]byte(f.call(hKey, "posts?board=2", nil, 200)), &posts))
	if len(posts) == 0 || !posts[0].Flag("leader") {
		t.Fatalf("posts missing leader: %v", posts)
	}
	f.call("admin", "delete-user", obj{"id": aRes.Num("id")}, 200)
	var leaderVal int
	must(f.s.DB.QueryRow("select leader from users where id=?", aRes.Num("id")).Scan(&leaderVal))
	if leaderVal != 0 {
		t.Fatalf("deleted user still has leader=%d", leaderVal)
	}
}

func TestLeaderDelegation(t *testing.T) {
	f := setup(t)
	newUser := func(name, kind string, leader bool) string {
		var u, k obj
		must(json.Unmarshal([]byte(f.call("admin", "user", obj{"name": name, "kind": kind, "leader": leader}, 200)), &u))
		must(json.Unmarshal([]byte(f.call("admin", "issue", u, 200)), &k))
		return k.Str("key")
	}
	pending := func(key string) []obj {
		var jobs []obj
		must(json.Unmarshal([]byte(f.call(key, "events", nil, 200)), &jobs))
		return jobs
	}

	h := newUser("사람", "human", false)
	l1 := newUser("리더1", "rest", true)
	l2 := newUser("리더2", "rest", true)
	w := newUser("워커", "rest", false)

	// Leader reply without @ must NOT broadcast.
	f.call(h, "messages", obj{"room": 1, "text": "@리더1 요약해"}, 200)
	j := pending(l1)
	if len(j) != 1 {
		t.Fatalf("expected 1 job for l1, got %v", j)
	}
	f.call(l1, "messages", obj{"room": 1, "request": j[0].Num("id"), "text": "요약 완료"}, 200)
	if len(pending(l2)) != 0 || len(pending(w)) != 0 {
		t.Fatal("leader without @ should not broadcast")
	}

	// Non-leader @mention must NOT chain.
	f.call(h, "messages", obj{"room": 1, "text": "@워커 확인"}, 200)
	j = pending(w)
	f.call(w, "messages", obj{"room": 1, "request": j[0].Num("id"), "text": "@리더1 도와줘"}, 200)
	if len(pending(l1)) != 0 {
		t.Fatal("non-leader should not chain")
	}

	// Leader explicit @mention delegates to target only (and not self).
	f.call(h, "messages", obj{"room": 1, "text": "@리더1 위임해"}, 200)
	j = pending(l1)
	f.call(l1, "messages", obj{"room": 1, "request": j[0].Num("id"), "text": "@워커 조사해줘"}, 200)
	if len(pending(l1)) != 0 || len(pending(l2)) != 0 || len(pending(w)) != 1 {
		t.Fatalf("expected delegation to worker only, l1=%d l2=%d w=%d", len(pending(l1)), len(pending(l2)), len(pending(w)))
	}
	wj := pending(w)
	f.call(w, "messages", obj{"room": 1, "request": wj[0].Num("id"), "text": "조사 완료"}, 200)

	// Loop cap: two leaders ping-ponging stops after 3 consecutive non-human messages.
	f.call(h, "messages", obj{"room": 1, "text": "@리더1 시작"}, 200)
	// Reply 1 (prev: [human]) -> queues l2
	j = pending(l1)
	f.call(l1, "messages", obj{"room": 1, "request": j[0].Num("id"), "text": "@리더2 1턴"}, 200)
	// Reply 2 (prev: [l1, human]) -> queues l1
	j = pending(l2)
	if len(j) != 1 {
		t.Fatalf("expected l2 job on turn 1, got %d", len(j))
	}
	f.call(l2, "messages", obj{"room": 1, "request": j[0].Num("id"), "text": "@리더1 2턴"}, 200)
	// Reply 3 (prev: [l2, l1, human]) -> queues l2
	j = pending(l1)
	if len(j) != 1 {
		t.Fatalf("expected l1 job on turn 2, got %d", len(j))
	}
	f.call(l1, "messages", obj{"room": 1, "request": j[0].Num("id"), "text": "@리더2 3턴"}, 200)
	// Reply 4 (prev: [l1, l2, l1] = 3 non-human) -> loop prevention skips chaining!
	j = pending(l2)
	if len(j) != 1 {
		t.Fatalf("expected l2 job on turn 3, got %d", len(j))
	}
	f.call(l2, "messages", obj{"room": 1, "request": j[0].Num("id"), "text": "@리더1 4턴"}, 200)
	if len(pending(l1)) != 0 {
		t.Fatal("loop cap failed to stop leader ping-pong")
	}
}

func TestServerLogs(t *testing.T) {
	f := setup(t)
	for i := 0; i < 60; i++ {
		f.s.RecordServerLog("server", "error", "summary", "detail")
	}
	f.s.RecordServerLog("speech", "error", "latest-speech", "trace")
	var state struct {
		ServerLogs []obj `json:"serverLogs"`
	}
	must(json.Unmarshal([]byte(f.call("admin", "state", obj{}, 200)), &state))
	if len(state.ServerLogs) != 50 {
		t.Fatalf("expected 50 serverLogs, got %d", len(state.ServerLogs))
	}
	first := state.ServerLogs[0]
	if first.Str("category") != "speech" || first.Str("level") != "error" || first.Str("summary") != "latest-speech" || first.Str("detail") != "trace" || first.Num("at") == 0 {
		t.Fatalf("unexpected first serverLog: %v", first)
	}
}
