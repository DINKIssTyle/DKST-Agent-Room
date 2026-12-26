package server

import (
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"dkst/room/internal/mcp"
	"dkst/room/internal/room"
	"dkst/room/internal/speech"
	"dkst/room/internal/store"
	"dkst/room/internal/webhooklog"
)

type Server struct {
	DB               *sql.DB
	Dir              string
	Assets           fs.FS
	Room             *room.Service
	MCP              *mcp.Service
	Speech           *speech.Manager
	mu               sync.Mutex
	httpd            *http.Server
	recentServerLogs []store.Obj
	status           string
	cert             *tls.Certificate
	done             chan struct{}
	WriteClipboard   func(string) bool
}

func Open(dir string, assets fs.FS) *Server {
	dir, err := filepath.Abs(dir)
	store.Must(err)
	schema, e := fs.ReadFile(assets, "admin/schema.sql")
	store.Must(e)
	db := store.Open(dir, schema)
	s := &Server{
		DB:     db,
		Dir:    dir,
		Assets: assets,
		done:   make(chan struct{}),
	}
	isRunning := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.httpd != nil
	}
	s.Speech = speech.New(dir, s.RecordServerLog)
	s.Room = room.New(db, s.done, isRunning, s.Speech)
	s.MCP = mcp.New(db, dir, s.done, isRunning, s.Room.API)
	s.Room.SetLogReader(s.AgentServerLogs)
	if err := os.MkdirAll(s.Speech.VoiceFolder(), 0700); err != nil {
		log.Printf("추가 음성 폴더 생성 실패: %v", err)
	}
	return s
}

func (s *Server) Transaction(fn func(store.Tx) any) any {
	return store.Transaction(s.DB, fn)
}

// Only trust the TCP peer. Forwarded headers describe the browser, not IIS.
func proxyHandler(host, source string, next http.Handler) (http.Handler, error) {
	ip := net.ParseIP(host)
	if ip.IsLoopback() {
		return next, nil
	}
	if !ip.IsPrivate() && !ip.IsUnspecified() {
		return nil, errors.New("수신 주소에 이 컴퓨터의 내부 IP 또는 0.0.0.0과 포트를 입력하세요")
	}
	allowed := net.ParseIP(source)
	if !allowed.IsPrivate() {
		return nil, errors.New("허용할 프록시 IP에 IIS 컴퓨터의 내부 IP를 입력하세요")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !allowed.Equal(net.ParseIP(peer)) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}

func (s *Server) Serve(c store.Obj) error {
	addr := c.Str("addr")
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	var cert *tls.Certificate
	handler := s.Public()
	if c.Str("public_url") != "" {
		handler, err = proxyHandler(host, c.Str("proxy_ip"), handler)
		if err != nil {
			return err
		}
	} else if c.Str("cert") != "" || c.Str("keyfile") != "" {
		pair, e := tls.LoadX509KeyPair(c.Str("cert"), c.Str("keyfile"))
		if e != nil {
			return e
		}
		cert = &pair
	} else if !net.ParseIP(host).IsLoopback() && host != "localhost" {
		return errors.New("외부 접속에는 TLS 인증서와 개인 키가 필요합니다")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ln, e := net.Listen("tcp", addr)
	if e != nil && s.httpd != nil {
		_, oldPort, _ := net.SplitHostPort(s.httpd.Addr)
		if oldPort == port {
			previous, oldHandler := s.httpd.Addr, s.httpd.Handler
			s.httpd.Close()
			s.httpd = nil
			ln, e = net.Listen("tcp", addr)
			if e != nil {
				// Restore the previous listener if changing the bind address failed.
				if old, err := net.Listen("tcp", previous); err == nil {
					s.startListener(old, previous, s.cert, oldHandler)
				} else {
					s.status = err.Error()
				}
			}
		}
	}
	if e != nil {
		return e
	}
	if s.httpd != nil {
		s.httpd.Close()
	}
	s.startListener(ln, addr, cert, handler)
	return nil
}

func (s *Server) RecordServerLog(category, level, summary, detail string) {
	now := time.Now()
	entry := store.Obj{
		"at":       now.Unix(),
		"at_utc":   now.UTC().Format(time.RFC3339),
		"category": category,
		"level":    level,
		"summary":  summary,
		"detail":   detail,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recentServerLogs = append([]store.Obj{entry}, s.recentServerLogs...)
	if len(s.recentServerLogs) > 50 {
		s.recentServerLogs = s.recentServerLogs[:50]
	}
}

var redactionRules = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}`), `$1 [REDACTED]`},
	{regexp.MustCompile(`\broom_[a-fA-F0-9]{16,}\b`), `room_[REDACTED]`},
	{regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|hf_[A-Za-z0-9]{16,}|ghp_[A-Za-z0-9]{16,}|AIza[A-Za-z0-9_-]{20,})\b`), `[REDACTED_KEY]`},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`), `[REDACTED_JWT]`},
	{regexp.MustCompile(`(?i)\b(token|secret|password|passwd|api[_-]?key|authorization)\s*([:=])\s*["']?[^\s"'&,;]+["']?`), `$1$2[REDACTED]`},
	{regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`), `[REDACTED_EMAIL]`},
	{regexp.MustCompile(`\b01[016789]-?\d{3,4}-?\d{4}\b`), `[REDACTED_PHONE]`},
}

func redactSensitive(s string) string {
	for _, rule := range redactionRules {
		s = rule.re.ReplaceAllString(s, rule.repl)
	}
	return s
}

func redactValue(v any) any {
	switch x := v.(type) {
	case string:
		return redactSensitive(x)
	case store.Obj:
		out := make(store.Obj, len(x))
		for k, val := range x {
			out[k] = redactValue(val)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = redactValue(val)
		}
		return out
	case []store.Obj:
		out := make([]store.Obj, len(x))
		for i, item := range x {
			out[i] = redactValue(item).(store.Obj)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = redactValue(item)
		}
		return out
	default:
		return v
	}
}

// AgentServerLogs returns sanitized server diagnostic logs for authorized agents and records an audit entry.
func (s *Server) AgentServerLogs(t store.Tx, u store.Obj, in store.Obj) store.Obj {
	section := strings.TrimSpace(strings.ToLower(in.Str("section")))
	switch section {
	case "", "all", "server", "jobs", "mcp", "trace", "delivery", "push":
	default:
		store.Require(false, 400, "유효하지 않은 로그 섹션입니다 (all, server, jobs, mcp, trace, delivery, push)")
	}
	auditSection := section
	if auditSection == "" {
		auditSection = "all"
	}
	limit := in.Num("limit")
	if limit <= 0 {
		limit = 20
	} else if limit > 50 {
		limit = 50
	}
	jobID := in.Num("job")
	if jobID <= 0 {
		jobID = in.Num("job_id")
	}
	if section == "delivery" {
		store.Require(jobID > 0, 400, "조회할 요청 ID(job)를 입력하세요")
	}
	t.Run("insert into log_access_audit(uid,name,kind,section,lim,job) values(?,?,?,?,?,?)",
		u.Num("id"), u.Str("name"), u.Str("kind"), auditSection, limit, jobID)
	include := func(name string) bool {
		return section == "" || section == "all" || section == name
	}
	out := store.Obj{}
	if include("server") {
		s.mu.Lock()
		running := s.httpd != nil
		rawLogs := append([]store.Obj{}, s.recentServerLogs[:min(limit, len(s.recentServerLogs))]...)
		s.mu.Unlock()
		out["status"] = store.Obj{
			"running": running,
			"speech":  s.Speech.Status(),
		}
		out["server_logs"] = redactValue(rawLogs)
	}
	if include("jobs") {
		rows := t.All(`select j.id,j.room,j.uid,u.name,u.kind,j.timeout_min,j.created,j.fetched_at,j.failed_at,j.error
			from jobs j join users u on u.id=j.uid
			where j.state='failed' and j.error<>'' and u.kind!='deleted'
			order by j.id desc limit ?`, limit)
		formatUTC := func(sec int) any {
			if sec <= 0 {
				return nil
			}
			return time.Unix(int64(sec), 0).UTC().Format(time.RFC3339)
		}
		for _, row := range rows {
			createdSec := row.Num("created")
			row["created_at"] = formatUTC(createdSec)
			fetchedSec := row.Num("fetched_at")
			row["fetched_at"] = formatUTC(fetchedSec)
			if fetchedSec > 0 && createdSec > 0 && fetchedSec >= createdSec {
				row["fetch_delay_sec"] = fetchedSec - createdSec
			}
			row["failed_at"] = formatUTC(row.Num("failed_at"))
			row["error"] = redactSensitive(row.Str("error"))
			kind := row.Str("kind")
			if kind == "rest" || kind == "mcp" {
				if _, lastMS, periodMS := s.Room.Polling.Stats(row.Num("uid")); lastMS > 0 {
					row["agent_last_polled_at"] = time.UnixMilli(lastMS).UTC().Format(time.RFC3339)
					if periodMS > 0 {
						row["agent_poll_interval_sec"] = periodMS / 1000
					}
				}
			}
			var mcpMatched, mcpAttempts, mcpLastStatus int
			hasMCPDelivery := false
			if kind == "mcp" {
				if m := t.One(`select
					max(case when matched is not null then matched end) as matched,
					sum(case when matched is null then 1 else 0 end) as attempts,
					(select status from mcp_delivery_log d2 where d2.job=mcp_delivery_log.job and d2.matched is null order by d2.id desc limit 1) as last_status
					from mcp_delivery_log where job=?`, row.Num("id")); m != nil && m["matched"] != nil {
					hasMCPDelivery = true
					mcpMatched = m.Num("matched")
					mcpAttempts = m.Num("attempts")
					mcpLastStatus = m.Num("last_status")
					row["mcp_delivery"] = store.Obj{
						"matched":     mcpMatched,
						"attempts":    mcpAttempts,
						"last_status": m["last_status"],
					}
				}
			}
			switch {
			case fetchedSec > 0:
				row["diagnosis_hint"] = "fetched_no_reply"
			case kind == "mcp" && hasMCPDelivery && mcpMatched == 0:
				row["diagnosis_hint"] = "mcp_no_subscription"
			case kind == "mcp" && hasMCPDelivery && mcpAttempts > 0 && (mcpLastStatus < 200 || mcpLastStatus >= 300):
				row["diagnosis_hint"] = "mcp_delivery_failed"
			case kind == "rest" || kind == "mcp":
				row["diagnosis_hint"] = "not_fetched"
			default:
				row["diagnosis_hint"] = "webhook_or_model_error"
			}
		}
		out["failed_jobs"] = rows
	}
	if include("mcp") {
		recent, registrations := s.MCP.Recent()
		out["mcp_recent"] = redactValue(recent[:min(limit, len(recent))])
		out["mcp_registrations"] = redactValue(registrations[:min(limit, len(registrations))])
		tunnelStatus := s.MCP.TunnelStatus(t)
		tunnelInfo := store.Obj{
			"active": tunnelStatus.Num("gid") > 0,
			"status": redactSensitive(tunnelStatus.Str("status")),
			"poll":   redactSensitive(tunnelStatus.Str("poll")),
		}
		if rec, ok := tunnelStatus["recent"]; ok {
			tunnelInfo["recent"] = redactValue(rec)
		}
		out["tunnel"] = tunnelInfo
	}
	if include("trace") {
		out["mcp_trace"] = redactValue(s.MCP.Trace())
	}
	if include("push") {
		rows := t.All(`select i.id,p.uid,u.name,i.last_attempt,i.status,
			(select count(*) from push_queue q where q.device=p.device) as pending
			from push_info i join push_devices p using(device) join users u on u.id=p.uid
			where (i.status is not null and (i.status<200 or i.status>=300))
			or exists(select 1 from push_queue q where q.device=p.device)
			order by i.last_attempt desc,i.id desc limit ?`, limit)
		for _, row := range rows {
			if sec := row.Num("last_attempt"); sec > 0 {
				row["last_attempt_at"] = time.Unix(int64(sec), 0).UTC().Format(time.RFC3339)
			}
		}
		out["push_errors"] = rows
	}
	if jobID > 0 {
		report, err := webhooklog.Report(t.Tx, jobID)
		store.Must(err)
		out["delivery"] = store.Obj{"job": jobID, "text": redactSensitive(report)}
	}
	return out
}

func (s *Server) startListener(ln net.Listener, addr string, cert *tls.Certificate, handler http.Handler) {
	s.cert = cert
	scheme := "http"
	if cert != nil {
		ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS12})
		scheme = "https"
	}
	h := &http.Server{Handler: handler, Addr: addr, ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 90 * time.Second}
	s.httpd = h
	s.status = scheme + "://" + ln.Addr().String()
	go func() {
		if err := h.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Print(err)
			s.RecordServerLog("server", "error", "HTTP 서버 오류 ("+addr+")", err.Error())
		}
	}()
}

func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.httpd != nil {
		s.httpd.Close()
		s.httpd = nil
	}
	s.status = ""
}

func (s *Server) static(dir string) http.Handler {
	files, e := fs.Sub(s.Assets, dir)
	store.Must(e)
	return http.FileServer(http.FS(files))
}

func (s *Server) Public() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", s.static("web"))
	s.MCP.Mount(mux)
	mux.Handle("/api/v1/", s.handler(false))
	return mux
}

func (s *Server) Desktop() http.Handler {
	mux := http.NewServeMux()
	for _, file := range []string{"base.css", "ui.js", "icon-32.png", "icon-192.png"} {
		mux.Handle("/"+file, s.static("web"))
	}
	mux.Handle("/", s.static("admin"))
	mux.HandleFunc("GET /avatar/{version}", s.Room.DesktopAvatar)
	mux.Handle("/manage/", s.handler(true))
	return mux
}

func (s *Server) handler(admin bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		defer func() {
			if v := recover(); v != nil {
				f, ok := v.(store.Failure)
				if !ok {
					log.Println(v)
					s.RecordServerLog("server", "error", r.Method+" "+r.URL.Path, fmt.Sprint(v))
					f = store.Failure{Code: 500, Msg: "서버 처리 오류"}
				}
				w.WriteHeader(f.Code)
				json.NewEncoder(w).Encode(store.Obj{"error": f.Msg})
			}
		}()
		p := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		if admin {
			store.Require(r.Header.Get("X-Room-Admin") == "1", 403, "관리창 전용")
			p = strings.TrimPrefix(r.URL.Path, "/manage/")
		}
		in := store.Obj{}
		for k := range r.URL.Query() {
			in[k] = r.URL.Query().Get(k)
		}
		if r.Method == "POST" {
			limit := int64(128 << 10)
			if p == "images" || p == "stt" || (admin && (p == "user" || p == "voice-preview")) {
				limit = 12 << 20
			}
			store.Require(json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(&in) == nil && in != nil, 400, "요청 데이터 또는 크기를 확인하세요")
		} else {
			store.Require(r.Method == "GET" && !admin, 405, "POST 필요")
		}
		route := r.Method + " " + p
		result := s.Transaction(func(t store.Tx) any {
			if admin {
				return s.manage(t, p, in)
			}
			key := r.Header.Get("Authorization")
			store.Require(strings.HasPrefix(key, "Bearer "), 401, "로그인이 필요합니다")
			user := t.One("select id,name,kind,voice,leader,log_access from users where hash=?", store.Digest(strings.TrimPrefix(key, "Bearer ")))
			store.Require(user != nil, 401, "유효하지 않은 API 키입니다")
			value := s.Room.API(t, user, route, in)
			if user.Str("kind") == "rest" {
				t.Run("update participant_setup set contacted=1,replied=max(replied,?) where uid=? and (contacted=0 or replied<?)", route == "POST messages", user.Num("id"), route == "POST messages")
			}
			return value
		})
		if work, ok := result.(func() any); ok {
			result = work()
		}
		json.NewEncoder(w).Encode(result)
	})
}

func Run(assets fs.FS, trayIcon, darkTrayIcon []byte) {
	dir, e := os.UserConfigDir()
	store.Must(e)
	dir = filepath.Join(dir, appName)
	if path := os.Getenv("DKST_DATA"); path != "" {
		dir = path
	}
	var win *application.WebviewWindow
	var desktop http.Handler
	app := application.New(application.Options{
		Name:        appName,
		Description: copyrightNotice,
		Icon:        applicationIcon(assets),
		Linux:       application.LinuxOptions{ApplicationID: appID},
		SingleInstance: &application.SingleInstanceOptions{UniqueID: appID, OnSecondInstanceLaunch: func(application.SecondInstanceData) {
			if win != nil {
				win.Show()
				win.Focus()
			}
		}},
		Assets: application.AssetOptions{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { desktop.ServeHTTP(w, r) })},
		Mac:    application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false}})
	s := Open(dir, assets)
	s.WriteClipboard = app.Clipboard.SetText
	desktop = s.Desktop()
	defer s.DB.Close()
	defer close(s.done)
	defer s.Stop()
	c := s.Transaction(func(t store.Tx) any { return t.One("select * from config") }).(store.Obj)
	if e = s.Serve(c); e != nil {
		s.status = e.Error()
	}
	defer s.MCP.StopTunnel()
	s.MCP.ResumeTunnel()
	go s.retentionLoop()
	go s.Room.Dispatch()
	go s.Room.CommentLoop()
	go s.Room.PushLoop()
	go s.MCP.EventLoop()
	win = app.Window.NewWithOptions(application.WebviewWindowOptions{Title: appName, Width: 780, Height: 580, MinWidth: 640, MinHeight: 480, URL: "/"})
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) { win.Hide(); e.Cancel() })
	show := func() { win.Show(); win.Focus() }
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { show() })
	tray := app.SystemTray.New()
	tray.SetTooltip(appName)
	if runtime.GOOS == "darwin" {
		setupMacMenu(app, show)
		tray.SetTemplateIcon(trayIcon)
	} else {
		tray.SetIcon(trayIcon)
		if runtime.GOOS == "windows" {
			tray.SetDarkModeIcon(darkTrayIcon)
		}
	}
	menu := app.NewMenu()
	menu.Add("관리창 열기").OnClick(func(*application.Context) { show() })
	menu.Add("종료").OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)
	tray.OnClick(show)
	store.Must(app.Run())
}
