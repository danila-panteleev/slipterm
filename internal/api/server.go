package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"slipterm/internal/config"
	"slipterm/internal/harness"
	"slipterm/internal/mcp"
	"slipterm/internal/session"
	"slipterm/internal/sshexec"
	"slipterm/internal/store"
)

type Server struct {
	st      *store.Store
	pool    *sshexec.Pool
	mgr     *session.Manager
	mcp     *mcp.Server
	cfg     *config.Config
	mux     *http.ServeMux
}

func New(st *store.Store, pool *sshexec.Pool, mgr *session.Manager, mcpSrv *mcp.Server, cfg *config.Config) *Server {
	s := &Server{st: st, pool: pool, mgr: mgr, mcp: mcpSrv, cfg: cfg, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	if s.cfg.Token == "" {
		return s.mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") || p == "/api/health" {
			s.mux.ServeHTTP(w, r)
			return
		}
		if s.validToken(r) {
			s.mux.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized: valid access token required"})
	})
}

func (s *Server) validToken(r *http.Request) bool {
	expected := s.cfg.Token
	if expected == "" {
		return true
	}
	candidates := []string{
		r.Header.Get("X-SlipTerm-Token"),
		r.URL.Query().Get("token"),
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		candidates = append(candidates, strings.TrimPrefix(h, "Bearer "))
	}
	for _, c := range candidates {
		if c != "" && subtle.ConstantTimeCompare([]byte(c), []byte(expected)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/health", s.health)
	m.HandleFunc("GET /api/kimi/status", s.kimiStatus)
	m.HandleFunc("GET /api/ssh/user-keys", s.userSSHKeys)
	m.HandleFunc("POST /api/ssh/use-user-key", s.useUserKey)
	m.HandleFunc("GET /api/harnesses", s.listHarnesses)

	m.HandleFunc("GET /api/tree", s.tree)

	m.HandleFunc("GET /api/servers", s.listServers)
	m.HandleFunc("POST /api/servers", s.createServer)
	m.HandleFunc("PUT /api/servers/{id}", s.updateServer)
	m.HandleFunc("DELETE /api/servers/{id}", s.deleteServer)
	m.HandleFunc("POST /api/servers/test", s.testServer)
	m.HandleFunc("POST /api/servers/{id}/connect", s.connectServer)
	m.HandleFunc("GET /api/servers/{id}/dirs", s.listDirs)
	m.HandleFunc("POST /api/servers/{id}/mkdir", s.mkdir)

	m.HandleFunc("GET /api/projects", s.listProjects)
	m.HandleFunc("POST /api/servers/{id}/projects", s.createProject)
	m.HandleFunc("DELETE /api/projects/{id}", s.deleteProject)

	m.HandleFunc("GET /api/projects/{id}/sessions", s.listSessions)
	m.HandleFunc("POST /api/projects/{id}/sessions", s.createSession)
	m.HandleFunc("PUT /api/sessions/{id}", s.updateSession)
	m.HandleFunc("DELETE /api/sessions/{id}", s.deleteSession)
	m.HandleFunc("GET /api/sessions/{id}/events", s.sessionEvents)
	m.HandleFunc("GET /api/sessions/{id}/runtime", s.sessionRuntime)

	m.Handle("/mcp/", s.mcp)

	m.HandleFunc("GET /api/ws", s.handleWS)
	m.HandleFunc("GET /api/terminal", s.handleTerminalWS)

	s.serveStatic()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	msg := http.StatusText(status)
	if err != nil {
		msg = err.Error()
	}
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
}

func statusForErr(err error) int {
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) kimiStatus(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"bin":       s.cfg.KimiBin,
		"found":     false,
		"version":   "",
		"logged_in": false,
	}
	if s.cfg.KimiBin != "" {
		if st, err := os.Stat(s.cfg.KimiBin); err == nil && !st.IsDir() {
			out["found"] = true
		}
	}
	if found, _ := out["found"].(bool); found {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		b, err := exec.CommandContext(ctx, s.cfg.KimiBin, "--version").CombinedOutput()
		if err == nil {
			out["version"] = strings.TrimSpace(string(b))
		}
	}
	home, _ := os.UserHomeDir()
	credDir := filepath.Join(home, ".kimi-code", "credentials")
	if entries, err := os.ReadDir(credDir); err == nil && len(entries) > 0 {
		out["logged_in"] = true
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) tree(w http.ResponseWriter, r *http.Request) {
	servers, err := s.st.ListServers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	projects, err := s.st.ListProjects("")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sessions, err := s.st.ListSessions("")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"servers":  servers,
		"projects": projects,
		"sessions": sessions,
	})
}

func (s *Server) listServers(w http.ResponseWriter, r *http.Request) {
	servers, err := s.st.ListServers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, servers)
}

func (s *Server) createServer(w http.ResponseWriter, r *http.Request) {
	var in store.ServerInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Host == "" || in.Username == "" {
		writeErr(w, http.StatusBadRequest, errors.New("host and username are required"))
		return
	}
	srv, err := s.st.CreateServer(&in)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, srv)
}

func (s *Server) updateServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in store.ServerInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// Keep existing secrets when left blank on edit
	cur, err := s.st.GetServer(id)
	if err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	if in.PrivateKey == "" {
		in.PrivateKey = cur.PrivateKey
	}
	if in.Passphrase == "" {
		in.Passphrase = cur.Passphrase
	}
	if in.Password == "" {
		in.Password = cur.Password
	}
	srv, err := s.st.UpdateServer(id, &in)
	if err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	s.pool.Invalidate(id)
	writeJSON(w, http.StatusOK, srv)
}

func (s *Server) deleteServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.st.DeleteServer(id); err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	s.pool.Invalidate(id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) testServer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
		store.ServerInput
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in := body.ServerInput
	creds := sshexec.Credentials{
		Host:       in.Host,
		Port:       in.Port,
		Username:   in.Username,
		AuthType:   in.AuthType,
		PrivateKey: in.PrivateKey,
		Passphrase: in.Passphrase,
		Password:   in.Password,
	}
	if body.ID != "" {
		saved, err := s.st.GetServer(body.ID)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		if creds.Host == "" {
			creds.Host = saved.Host
			creds.Port = saved.Port
			creds.Username = saved.Username
			creds.AuthType = saved.AuthType
			creds.PrivateKey = saved.PrivateKey
			creds.Passphrase = saved.Passphrase
			creds.Password = saved.Password
		}
		creds.HostKeyFingerprint = saved.HostKeyFingerprint
	}
	if creds.Host == "" || creds.Username == "" {
		writeErr(w, http.StatusBadRequest, errors.New("host and username required"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	cli, fp, err := sshexec.Dial(ctx, creds, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer cli.Close()
	// Run trivial command to verify session channel works
	sess, err := cli.NewSession()
	if err == nil {
		_ = sess.Run("true")
		sess.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "fingerprint": fp})
}

func (s *Server) connectServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx, id); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) listDirs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p := r.URL.Query().Get("path")
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	realPath, entries, err := sshexec.ListRemoteDirs(ctx, s.pool, id, p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": realPath, "entries": entries})
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Name == "" || strings.Contains(body.Name, "/") {
		writeErr(w, http.StatusBadRequest, errors.New("valid folder name required"))
		return
	}
	dir := path.Join(body.Parent, body.Name)
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	rp, err := sshexec.MkdirRemote(ctx, s.pool, id, dir)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": rp})
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.st.ListProjects(r.URL.Query().Get("server_id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, projects)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	serverID := r.PathValue("id")
	var body struct {
		Name       string `json:"name"`
		RemotePath string `json:"remote_path"`
		CreateDir  bool   `json:"create_dir"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.RemotePath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("remote_path is required"))
		return
	}
	if body.CreateDir {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		rp, err := sshexec.MkdirRemote(ctx, s.pool, serverID, body.RemotePath)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		body.RemotePath = rp
	}
	p, err := s.st.CreateProject(serverID, body.Name, body.RemotePath)
	if err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessions, err := s.st.ListSessions(id)
	if err == nil {
		for _, sess := range sessions {
			_ = s.mgr.Cancel(sess.ID)
			s.mgr.RemoveSessionState(sess.ID)
		}
	}
	if err := s.st.DeleteProject(id); err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.st.ListSessions(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, sessions)
}

func (s *Server) listHarnesses(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, harness.Default().List())
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title   string `json:"title"`
		Harness string `json:"harness"`
	}
	_ = decodeJSON(r, &body)
	h := body.Harness
	if h == "" {
		h = harness.KimiCodeID
	}
	if _, ok := harness.Default().Get(h); !ok {
		writeErr(w, http.StatusBadRequest, errors.New("unknown harness: "+h+" (available: kimi-code)"))
		return
	}
	sess, err := s.st.CreateSession(r.PathValue("id"), body.Title, h)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

func (s *Server) updateSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title *string `json:"title"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Title == nil || strings.TrimSpace(*body.Title) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("title required"))
		return
	}
	id := r.PathValue("id")
	if err := s.st.UpdateSessionMeta(id, body.Title, nil, nil); err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	sess, _ := s.st.GetSession(id)
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_ = s.mgr.Cancel(id)
	s.mgr.RemoveSessionState(id)
	if err := s.st.DeleteSession(id); err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) sessionEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	events, err := s.st.ListEvents(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]map[string]any, 0, len(events))
	for _, e := range events {
		m := map[string]any{}
		if err := json.Unmarshal(e.Payload, &m); err != nil {
			continue
		}
		m["seq"] = e.Seq
		m["kind"] = e.Kind
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) sessionRuntime(w http.ResponseWriter, r *http.Request) {
	info, err := s.mgr.SessionRuntimeInfo(r.PathValue("id"))
	if err != nil {
		writeErr(w, statusForErr(err), err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) serveStatic() {
	if s.cfg.WebDist == "" {
		return
	}
	dist, err := filepath.Abs(s.cfg.WebDist)
	if err != nil {
		return
	}
	fs := http.FileServer(http.Dir(dist))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/mcp/") {
			http.NotFound(w, r)
			return
		}
		p := filepath.Join(dist, filepath.Clean(r.URL.Path))
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			http.ServeFile(w, r, filepath.Join(dist, "index.html"))
			return
		}
		fs.ServeHTTP(w, r)
	})
}

func (s *Server) logf(format string, args ...any) {
	log.Printf(format, args...)
}
