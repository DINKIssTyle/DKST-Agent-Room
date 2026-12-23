package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dkst/room/internal/store"
)

// This audience can never equal an HTTPS OAuth resource.
const TunnelBase = "urn:dkst:room-tunnel"

var tunnelID = regexp.MustCompile(`^tunnel_[A-Za-z0-9_-]{4,160}$`)

type roomTunnel struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	status atomic.Value
	poll   atomic.Value
	recent []store.Obj // guarded by Service.mu
}

func (m *roomTunnel) stopLocked() {
	if m.cancel != nil {
		m.cancel()
		<-m.done
		m.cancel = nil
	}
	m.status.Store("중지됨")
}

func (m *roomTunnel) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

func (s *Service) StopTunnel() {
	s.tunnel.stop()
}

func (s *Service) TunnelStatusText() string {
	status, _ := s.tunnel.status.Load().(string)
	return status
}

func (s *Service) TunnelStatus(t store.Tx) store.Obj {
	v := t.One("select tunnel,executable,uid,gid,(select replied from grant_activity where gid=room_tunnel.gid) as replied from room_tunnel")
	if v == nil {
		v = store.Obj{}
	}
	status, _ := s.tunnel.status.Load().(string)
	if v.Num("gid") == 0 {
		status = "중지됨"
	}
	if v.Num("gid") != 0 {
		v["poll"], _ = s.tunnel.poll.Load().(string)
		s.mu.Lock()
		v["recent"] = append([]store.Obj{}, s.tunnel.recent...)
		s.mu.Unlock()
	}
	v["status"] = status
	return v
}

func tunnelAAD(c store.Obj) []byte {
	return []byte(store.Pack([]any{"room-tunnel", c.Str("tunnel"), c.Str("executable"), c.Num("uid")}))
}

func (s *Service) ConfigureTunnel(t store.Tx, in store.Obj) {
	id, path, uid := strings.TrimSpace(in.Str("tunnel")), strings.TrimSpace(in.Str("executable")), in.Num("uid")
	store.Require(tunnelID.MatchString(id), 400, "Agent Room 전용 터널 ID를 입력하세요.")
	info, err := os.Stat(path)
	store.Require(filepath.IsAbs(path) && err == nil && info.Mode().IsRegular(), 400, "설치한 tunnel-client 실행 파일을 선택하세요.")
	store.Require(t.One("select id from users where id=? and kind='mcp' and active and hash is not null", uid) != nil, 400, "키가 발급된 활성 MCP 에이전트를 선택하세요.")
	store.Require(t.One("select uid from room_tunnel where uid<>?", uid) == nil, 409, "다른 참여자의 전용 터널이 있습니다. 먼저 해당 터널 설정을 삭제하세요.")
	key := strings.TrimSpace(in.Str("runtime"))
	c := store.Obj{"tunnel": id, "executable": path, "uid": uid}
	var sealed []byte
	if key == "" {
		old := t.One("select sealed from room_tunnel where tunnel=? and executable=? and uid=?", id, path, uid)
		store.Require(old != nil, 400, "처음 설정하거나 연결 대상을 변경할 때는 터널 실행용 키를 입력하세요.")
		sealed = old["sealed"].([]byte)
	} else {
		store.Require(len(key) >= 10 && len(key) <= 4096 && !strings.ContainsAny(key, " \t\r\n\x00"), 400, "터널 실행용 키를 확인하세요.")
		sealed = store.KeyCipher(s.dir, true).Seal(nil, nil, []byte(key), tunnelAAD(c))
	}
	t.Run("delete from oauth_grants where client='room-tunnel'")
	gid := t.Run("insert into oauth_grants(uid,client,resource,expires,until_at) values(?,'room-tunnel',?,253402300799,253402300799)", uid, TunnelBase+"/mcp")
	t.Run("insert or replace into room_tunnel(id,tunnel,executable,uid,sealed,gid) values(1,?,?,?,?,?)", id, path, uid, sealed, gid)
}

func (s *Service) ResumeTunnel() {
	m := &s.tunnel
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	defer func() {
		if recover() != nil {
			m.status.Store("저장한 터널 키를 확인하세요.")
		}
	}()
	secret := store.Token()
	c := store.Transaction(s.db, func(t store.Tx) any {
		c := t.One("select * from room_tunnel where gid is not null")
		if c != nil {
			t.Run("update oauth_grants set access=? where id=? and client='room-tunnel'", store.Digest(secret), c.Num("gid"))
		}
		return c
	}).(store.Obj)
	if c == nil {
		return
	}
	key, e := store.KeyCipher(s.dir, false).Open(nil, nil, c["sealed"].([]byte), tunnelAAD(c))
	store.Must(e)
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.done = make(chan struct{})
	s.mu.Lock()
	s.tunnel.recent = nil
	s.mu.Unlock()
	m.status.Store("시작 중")
	go func() {
		defer close(m.done)
		for ctx.Err() == nil {
			if !s.TunnelActive(c.Num("gid")) {
				return
			}
			s.runTunnel(ctx, c, string(key), secret)
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
}

func (s *Service) TunnelActive(gid int) bool {
	var active int
	return s.db.QueryRow("select 1 from room_tunnel where gid=?", gid).Scan(&active) == nil
}

func tunnelProfile(id, addr, health string) string {
	return store.Pack(store.Obj{"config_version": 1,
		"control_plane": store.Obj{"base_url": "https://api.openai.com", "tunnel_id": id, "api_key": "env:DKST_ROOM_RUNTIME"},
		"mcp":           store.Obj{"oauth_discovery": "disabled", "server_urls": []store.Obj{{"channel": "main", "url": "http://" + addr + "/mcp"}}, "extra_headers": store.Obj{"Authorization": "env:DKST_ROOM_LOCAL"}, "startup_wait_timeout": "10s"},
		"health":        store.Obj{"listen_addr": health}, "admin_ui": store.Obj{"open_browser": false}})
}

func (s *Service) TunnelHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Origin") != "" {
			w.WriteHeader(403)
			return
		}
		response := &mcpResponse{ResponseWriter: w, status: 200}
		s.handleRPC(response, r, TunnelBase)
		// Only known RPC names, never arguments or headers. Startup probes also use MCP.
		if response.rpc != "" {
			s.mu.Lock()
			recent := s.tunnel.recent
			s.tunnel.recent = append([]store.Obj{{"at": time.Now().Unix(), "rpc": response.rpc, "status": response.status}}, recent[:min(7, len(recent))]...)
			s.mu.Unlock()
		}
	})
	return mux
}

func (s *Service) runTunnel(ctx context.Context, c store.Obj, key, secret string) {
	m := &s.tunnel
	m.poll.Store("")
	defer m.poll.Store("")
	m.status.Store("로컬 포트 준비 실패 · 재시도 대기")
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return
	}
	defer ln.Close()
	probe, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return
	}
	health := probe.Addr().String()
	defer probe.Close()
	dir := filepath.Join(s.dir, "tunnel")
	m.status.Store("프로필 저장 실패 · 재시도 대기")
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	file, e := os.CreateTemp(dir, "room-*.yaml")
	if e != nil {
		return
	}
	defer os.Remove(file.Name())
	_, e = file.WriteString(tunnelProfile(c.Str("tunnel"), ln.Addr().String(), health))
	if file.Close() != nil || e != nil {
		return
	}
	srv := &http.Server{Handler: s.TunnelHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	cmd := exec.CommandContext(ctx, c.Str("executable"), "run", "--config", file.Name())
	cmd.Dir = dir
	configureTunnelProcess(cmd)
	for _, v := range os.Environ() {
		name, _, _ := strings.Cut(strings.ToUpper(v), "=")
		if strings.HasPrefix(name, "CONTROL_PLANE_") || strings.HasPrefix(name, "MCP_") || strings.HasPrefix(name, "DKST_") || strings.HasPrefix(name, "OPENAI_") || strings.HasPrefix(name, "TUNNEL_") {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, "DKST_ROOM_RUNTIME="+key, "DKST_ROOM_LOCAL=Bearer "+secret)
	probe.Close()
	if cmd.Start() != nil {
		m.status.Store("클라이언트 실행 실패 · 실행 파일과 권한을 확인하세요.")
		return
	}
	m.status.Store("연결 대기 중")
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for {
		select {
		case <-ctx.Done():
			<-exited
			return
		case <-exited:
			m.status.Store("클라이언트 종료 · ID와 키 확인 후 자동 재시도")
			return
		case <-ticker.C:
			if !s.TunnelActive(c.Num("gid")) {
				cmd.Process.Kill()
				<-exited
				return
			}
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+health+"/readyz", nil)
			res, err := client.Do(req)
			ready := err == nil && res.StatusCode == 200
			if err == nil {
				res.Body.Close()
			}
			m.poll.Store(TunnelPolling(ctx, &client, health))
			if ready {
				m.status.Store("클라이언트 준비됨")
			} else {
				m.status.Store("연결 대기 중 · 네트워크와 실행용 키를 확인하세요.")
			}
		}
	}
}

// /readyz checks local readiness. The control-plane endpoint itself returns
// 200 even when OpenAI rejects the poll, so inspect its JSON snapshot.
func TunnelPolling(ctx context.Context, client *http.Client, health string) string {
	const unknown = "OpenAI 폴링 상태 확인 불가"
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+health+"/health/control-plane", nil)
	if err != nil {
		return unknown
	}
	res, err := client.Do(req)
	if err != nil {
		return unknown
	}
	defer res.Body.Close()
	var snap struct {
		Component, Status, State string
		Details                  struct {
			HTTP     int       `json:"http_status"`
			Failures int       `json:"consecutive_failures"`
			Success  time.Time `json:"last_success"`
			Retry    time.Time `json:"next_retry"`
		}
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 32768)).Decode(&snap) != nil || snap.Component != "control-plane" {
		return unknown
	}
	d := snap.Details
	if snap.Status == "ok" && snap.State == "polling" && d.Failures == 0 {
		if d.Success.IsZero() {
			return "OpenAI 응답 대기 중"
		}
		return "OpenAI 폴링 정상 · 최근 성공 " + d.Success.Local().Format("15:04:05")
	}
	if snap.State == "starting" {
		return "OpenAI 폴링 시작 중"
	}
	msg := "OpenAI 폴링 확인 필요"
	if d.HTTP >= 400 && d.HTTP <= 599 {
		msg = "OpenAI 폴링 HTTP " + strconv.Itoa(d.HTTP)
		switch d.HTTP {
		case 429:
			msg += " · 요청 한도 초과"
		case 401, 403:
			msg += " · 실행용 키와 프로젝트 권한 확인"
		case 404:
			msg += " · 터널 ID와 프로젝트 확인"
		}
	}
	if !d.Retry.IsZero() {
		msg += " · 재시도 " + d.Retry.Local().Format("15:04:05")
	}
	return msg
}
