package server

import (
	"context"
	"crypto/cipher"
	"database/sql"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"

	"dkst/room/internal/mcp"
	"dkst/room/internal/room"
	"dkst/room/internal/speech"
	"dkst/room/internal/store"
)

type (
	server      = Server
	obj         = store.Obj
	tx          = store.Tx
	pollTracker = room.PollTracker
)

const (
	chatRedirect = mcp.ChatRedirect
	museRedirect = mcp.MuseRedirect
	mcpScope     = mcp.Scope
	tunnelBase   = mcp.TunnelBase
	freeEvent    = room.FreeEvent
	freePrompt   = room.FreePrompt
	requested    = room.RequestedEvent
)

var (
	repoRoot, _ = filepath.Abs(filepath.Join("..", ".."))
	assets      = os.DirFS(repoRoot)
)

func openServer(dir string) *Server { return Open(dir, assets) }

func readAsset(name string) ([]byte, error)   { return fs.ReadFile(assets, name) }
func asObj(a any) obj                         { return store.AsObj(a) }
func must(err error)                          { store.Must(err) }
func pack(v any) string                       { return store.Pack(v) }
func digest(k string) string                  { return store.Digest(k) }
func token() string                           { return store.Token() }
func migrateMCPIssuer(db *sql.DB)             { store.MigrateMCPIssuer(db) }
func validAvatar(v string) bool               { return room.ValidAvatar(v) }
func regularInterval(gaps []int64) int64      { return room.RegularInterval(gaps) }
func validPushEndpoint(raw string) bool       { return room.ValidPushEndpoint(raw) }
func publicDestination(a netip.Addr) bool     { return mcp.PublicDestination(a) }
func registrationFields(r json.RawMessage) obj { return mcp.RegistrationFields(r) }
func tunnelPolling(ctx context.Context, client *http.Client, health string) string {
	return mcp.TunnelPolling(ctx, client, health)
}
func pythonAt(dir string) string { return speech.PythonAt(dir) }

func (s *Server) keyCipher(create bool) cipher.AEAD        { return store.KeyCipher(s.Dir, create) }
func (s *Server) callTool(t tx, u obj, p obj) obj          { return s.MCP.CallTool(t, u, p) }
func (s *Server) mcpTrace() obj                            { return s.MCP.Trace() }
func (s *Server) configureTunnel(t tx, in obj)             { s.MCP.ConfigureTunnel(t, in) }
func (s *Server) tunnelActive(gid int) bool                { return s.MCP.TunnelActive(gid) }
