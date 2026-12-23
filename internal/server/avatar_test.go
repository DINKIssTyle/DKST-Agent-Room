package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnimatedAvatar(t *testing.T) {
	f := setup(t)
	h := f.user("나", "human", "")
	for _, typ := range []string{"gif", "webp"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, "tests", "avatar."+typ))
		must(err)
		data := "data:image/" + typ + ";base64," + base64.StdEncoding.EncodeToString(raw)
		if validAvatar(data[:len(data)-8]) || validAvatar(strings.Replace(data, typ, "png", 1)) {
			t.Fatal("accepted invalid avatar")
		}
		f.call("admin", "user", obj{"name": "나", "kind": "human", "id": 1, "avatar": data}, 200)
		var me, photo obj
		must(json.Unmarshal([]byte(f.call(h, "me", nil, 200)), &me))
		version := me.Str("avatar")
		must(json.Unmarshal([]byte(f.call(h, "avatars?version="+version, nil, 200)), &photo))
		if data != photo.Str("data") {
			t.Fatal("changed avatar")
		}
		if strings.Contains(f.call("admin", "state", obj{}, 200), data) {
			t.Fatal("embedded avatar")
		}
		w := httptest.NewRecorder()
		f.s.Desktop().ServeHTTP(w, httptest.NewRequest("GET", "/avatar/"+version, nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/"+typ || w.Body.String() != string(raw) {
			t.Fatal("desktop avatar", w.Code, w.Header())
		}
	}
}
