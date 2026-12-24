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
	entry := store.Obj{
		"at":       time.Now().Unix(),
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
			if p == "images" || p == "stt" || (admin && p == "user") {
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
			user := t.One("select id,name,kind,voice,leader from users where hash=?", store.Digest(strings.TrimPrefix(key, "Bearer ")))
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
