package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"slipterm/internal/acp"
	"slipterm/internal/config"
	"slipterm/internal/sshexec"
	"slipterm/internal/store"
)

type WSEvent struct {
	Type      string         `json:"type"`
	SessionID string         `json:"session_id,omitempty"`
	Item      map[string]any `json:"item,omitempty"`
	Status    string         `json:"status,omitempty"`
	Error     string         `json:"error,omitempty"`
	Payload   map[string]any `json:"payload,omitempty"`
}

type termState struct {
	id   string
	proc *sshexec.RemoteProc
}

type sessState struct {
	mgr *Manager
	id  string

	mu         sync.Mutex
	ensureMu   sync.Mutex
	loaded     bool
	session    *store.Session
	serverID   string
	serverHost string
	projectPath string
	sandboxDir string
	mcpToken   string

	initializedGen int64
	running        bool
	cancelRun      context.CancelFunc
	lastRunErr     string

	nextSeq     int64
	items       map[int64]map[string]any
	toolSeq     map[string]int64
	curTextSeq  int64
	curThSeq    int64
	planSeq     int64
	dirty       map[int64]bool

	terminals    map[string]*termState
	pendingPerms map[string]chan string
	permInfos    map[string]map[string]any

	configOptions []map[string]any
	modes        map[string]any
	commands     []map[string]any
}

type Manager struct {
	st   *store.Store
	pool *sshexec.Pool
	cfg  *config.Config
	acp  *acp.Client

	mu        sync.Mutex
	states    map[string]*sessState
	byKimiID  map[string]*sessState
	tokens    map[string]*sessState
	subs      map[chan WSEvent]struct{}
	mcpURL    string

	catalogMu      sync.Mutex
	catalogGen     int64
	catalogOptions []map[string]any
	catalogModes   map[string]any
	catalogCmds    []map[string]any
}

func NewManager(st *store.Store, pool *sshexec.Pool, cfg *config.Config) *Manager {
	m := &Manager{
		st:       st,
		pool:     pool,
		cfg:      cfg,
		states:   make(map[string]*sessState),
		byKimiID: make(map[string]*sessState),
		tokens:   make(map[string]*sessState),
		subs:     make(map[chan WSEvent]struct{}),
		mcpURL:   "http://127.0.0.1:8080",
	}
	m.acp = acp.NewClient(cfg.KimiBin, m)
	go m.flushLoop()
	return m
}

func (m *Manager) SetMCPBaseURL(u string) {
	m.mu.Lock()
	m.mcpURL = strings.TrimRight(u, "/")
	m.mu.Unlock()
}

func (m *Manager) Close() {
	m.acp.Stop()
	m.pool.Close()
}

func (m *Manager) Subscribe(buf int) (<-chan WSEvent, func()) {
	ch := make(chan WSEvent, buf)
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	m.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			m.mu.Lock()
			delete(m.subs, ch)
			m.mu.Unlock()
		})
	}
}

func (m *Manager) broadcast(ev WSEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.subs {
		select {
		case ch <- ev:
		default:
			// Drop slow subscriber rather than blocking agent stream
			delete(m.subs, ch)
			close(ch)
		}
	}
}

func (m *Manager) getState(id string) (*sessState, error) {
	m.mu.Lock()
	if s := m.states[id]; s != nil {
		m.mu.Unlock()
		return s, nil
	}
	m.mu.Unlock()

	sess, err := m.st.GetSession(id)
	if err != nil {
		return nil, err
	}
	proj, err := m.st.GetProject(sess.ProjectID)
	if err != nil {
		return nil, err
	}
	srv, err := m.st.GetServer(proj.ServerID)
	if err != nil {
		return nil, err
	}
	sandbox := filepath.Join(m.cfg.DataDir, "workspaces", sess.ID)
	if err := os.MkdirAll(sandbox, 0o700); err != nil {
		return nil, err
	}

	s := &sessState{
		mgr:          m,
		id:           sess.ID,
		session:      sess,
		serverID:     proj.ServerID,
		serverHost:   srv.Host,
		projectPath:  proj.RemotePath,
		sandboxDir:   sandbox,
		mcpToken:     strings.ReplaceAll(uuid.NewString(), "-", ""),
		items:        make(map[int64]map[string]any),
		toolSeq:      make(map[string]int64),
		dirty:        make(map[int64]bool),
		terminals:    make(map[string]*termState),
		pendingPerms: make(map[string]chan string),
		permInfos:    make(map[string]map[string]any),
	}

	s.mu.Lock()
	events, err := m.st.ListEvents(id)
	if err == nil {
		for _, e := range events {
			var p map[string]any
			if json.Unmarshal(e.Payload, &p) == nil {
				p["_kind"] = e.Kind
				s.items[e.Seq] = p
				if e.Kind == "tool" {
					if tcid, ok := p["toolCallId"].(string); ok {
						s.toolSeq[tcid] = e.Seq
					}
				}
			}
			if e.Seq >= s.nextSeq {
				s.nextSeq = e.Seq + 1
			}
		}
	}
	if s.nextSeq == 0 {
		s.nextSeq = 1
	}
	s.mu.Unlock()

	m.mu.Lock()
	if existing := m.states[id]; existing != nil {
		m.mu.Unlock()
		return existing, nil
	}
	m.states[id] = s
	m.tokens[s.mcpToken] = s
	m.byKimiID[sess.KimiSessionID] = s
	m.mu.Unlock()
	return s, nil
}

func (m *Manager) ResolveToken(token string) (serverID, projectPath, localPrefix string, ok bool) {
	m.mu.Lock()
	s := m.tokens[token]
	m.mu.Unlock()
	if s == nil {
		// Token may belong to a session created before restart; try lazy lookup is not needed for active runs.
		return "", "", "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.serverID, s.projectPath, s.sandboxDir, true
}

func (m *Manager) writeSandboxFiles(s *sessState) error {
	if err := os.MkdirAll(filepath.Join(s.sandboxDir, ".kimi-code"), 0o700); err != nil {
		return err
	}
	agentsMD := fmt.Sprintf(`# Remote SSH Bridge Session (SlipTerm)

You are running inside the Kimi Code harness on a CENTRAL server, bridged to a REMOTE server (%s) over SSH.

- Project root on the REMOTE server: `+"`%s`"+`
- ALL shell commands (Bash) and file reads/writes (Read, Write, Edit) are executed on the REMOTE server over SSH — they do NOT run on the local machine.
- Treat all paths as paths on the REMOTE server. The local sandbox directory is only a harness placeholder.
- Built-in Glob and Grep tools are DISABLED because in ACP mode they would search the local filesystem instead of the remote server.
- To find files by name or search file contents, ALWAYS use the MCP tools from server slipterm-ssh: ssh_glob and ssh_grep (e.g. mcp__slipterm-ssh__ssh_glob / mcp__slipterm-ssh__ssh_grep). Do not rely on ripgrep/fd being installed remotely for your own logic unless checking first.
`, s.serverHost, s.projectPath)
	if err := os.WriteFile(filepath.Join(s.sandboxDir, "AGENTS.md"), []byte(agentsMD), 0o600); err != nil {
		return err
	}
	localTOML := `[[permission.rules]]
decision = "deny"
pattern = "Glob"
scope = "project"
reason = "Local Glob is disabled by SlipTerm SSH bridge. Use MCP tool ssh_glob (from slipterm-ssh server) instead."

[[permission.rules]]
decision = "deny"
pattern = "Grep"
scope = "project"
reason = "Local Grep is disabled by SlipTerm SSH bridge. Use MCP tool ssh_grep (from slipterm-ssh server) instead."
`
	return os.WriteFile(filepath.Join(s.sandboxDir, ".kimi-code", "local.toml"), []byte(localTOML), 0o600)
}

func (m *Manager) mapPath(s *sessState, p string) string {
	if p == "" {
		return s.projectPath
	}
	if p == s.sandboxDir {
		return s.projectPath
	}
	if strings.HasPrefix(p, s.sandboxDir+"/") {
		return strings.TrimSuffix(s.projectPath, "/") + strings.TrimPrefix(p, s.sandboxDir)
	}
	if strings.HasPrefix(p, "/") {
		return p
	}
	return path.Join(s.projectPath, p)
}

func (m *Manager) ensureACPSession(ctx context.Context, s *sessState) error {
	s.ensureMu.Lock()
	defer s.ensureMu.Unlock()

	gen, err := m.acp.EnsureStarted(ctx)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.initializedGen == gen && s.session.KimiSessionID != "" {
		s.mu.Unlock()
		return nil
	}
	sessID := s.session.KimiSessionID
	s.mu.Unlock()

	if err := m.writeSandboxFiles(s); err != nil {
		return err
	}
	m.mcpURL = m.getMCPURL()
	mcpServers := []map[string]any{
		{"name": "slipterm-ssh", "url": m.mcpURL + "/mcp/" + s.mcpToken, "headers": []any{}},
	}

	type newResp struct {
		SessionID     string           `json:"sessionId"`
		Modes         map[string]any   `json:"modes"`
		ConfigOptions []map[string]any `json:"configOptions"`
	}

	applyResp := func(r newResp, kimiID string) {
		if len(r.ConfigOptions) > 0 {
			m.catalogMu.Lock()
			m.catalogOptions = r.ConfigOptions
			if r.Modes != nil {
				m.catalogModes = r.Modes
			}
			m.catalogGen = gen
			m.catalogMu.Unlock()
		}
		s.mu.Lock()
		s.session.KimiSessionID = kimiID
		s.initializedGen = gen
		if len(r.ConfigOptions) > 0 {
			s.configOptions = r.ConfigOptions
		} else {
			m.catalogMu.Lock()
			s.configOptions = copyOptionsSlice(m.catalogOptions)
			m.catalogMu.Unlock()
		}
		s.configOptions = overlayOptions(s.configOptions, desiredOptions(s.session))
		if r.Modes != nil {
			s.modes = r.Modes
		} else {
			m.catalogMu.Lock()
			s.modes = m.catalogModes
			m.catalogMu.Unlock()
		}
		s.curTextSeq = 0
		s.curThSeq = 0
		s.mu.Unlock()
		m.mu.Lock()
		m.byKimiID[kimiID] = s
		m.mu.Unlock()
		_ = m.st.UpdateSessionKimiID(s.id, kimiID)
	}

	if sessID != "" {
		var r newResp
		err := m.acp.Call(ctx, "session/resume", map[string]any{
			"sessionId":  sessID,
			"cwd":        s.sandboxDir,
			"mcpServers": mcpServers,
		}, &r)
		if err != nil {
			err = m.acp.Call(ctx, "session/load", map[string]any{
				"sessionId":  sessID,
				"cwd":        s.sandboxDir,
				"mcpServers": mcpServers,
			}, &r)
		}
		if err == nil {
			if r.SessionID == "" {
				r.SessionID = sessID
			}
			applyResp(r, r.SessionID)
			m.applySessionConfig(ctx, s)
			return nil
		}
		log.Printf("session resume/load failed for %s, creating new: %v", s.id, err)
	}

	var nr newResp
	if err := m.acp.Call(ctx, "session/new", map[string]any{
		"cwd":        s.sandboxDir,
		"mcpServers": mcpServers,
	}, &nr); err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	applyResp(nr, nr.SessionID)
	m.applySessionConfig(ctx, s)
	return nil
}

func desiredOptions(sess *store.Session) map[string]string {
	out := map[string]string{}
	for k, v := range sess.Options {
		if v != "" {
			out[k] = v
		}
	}
	if sess.Mode != "" {
		out["mode"] = sess.Mode
	}
	if sess.Model != "" {
		out["model"] = sess.Model
	}
	return out
}

func applySessionConfigOrder(opts map[string]string) []string {
	var order []string
	if _, ok := opts["model"]; ok {
		order = append(order, "model")
	}
	for k := range opts {
		if k != "model" && k != "mode" && opts[k] != "" {
			order = append(order, k)
		}
	}
	if _, ok := opts["mode"]; ok && opts["mode"] != "" {
		order = append(order, "mode")
	}
	return order
}

func (m *Manager) applySessionConfig(ctx context.Context, s *sessState) {
	s.mu.Lock()
	want := desiredOptions(s.session)
	s.mu.Unlock()
	for _, key := range applySessionConfigOrder(want) {
		val := want[key]
		var err error
		if key == "mode" {
			err = m.setMode(ctx, s, val)
		} else {
			err = m.setConfig(ctx, s, key, val)
		}
		if err != nil {
			log.Printf("apply session config %s=%s failed: %v", key, val, err)
		}
	}
}

func (m *Manager) setMode(ctx context.Context, s *sessState, mode string) error {
	s.mu.Lock()
	kimiID := s.session.KimiSessionID
	s.mu.Unlock()
	var res struct {
		ConfigOptions []map[string]any `json:"configOptions"`
	}
	err := m.acp.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": kimiID, "configId": "mode", "value": mode,
	}, &res)
	if err != nil {
		err = m.acp.Call(ctx, "session/set_mode", map[string]any{
			"sessionId": kimiID, "modeId": mode,
		}, &res)
	}
	if err == nil {
		s.mu.Lock()
		if len(res.ConfigOptions) > 0 {
			s.configOptions = res.ConfigOptions
			syncOptionsFromConfig(s.session, res.ConfigOptions)
		}
		s.session.Mode = mode
		if s.session.Options == nil {
			s.session.Options = map[string]string{}
		}
		s.session.Options["mode"] = mode
		optsCopy := copyStringMap(s.session.Options)
		s.mu.Unlock()
		_ = m.st.UpdateSessionMeta(s.id, nil, &mode, nil)
		_ = m.st.SaveSessionOptions(s.id, optsCopy)
		m.broadcastSessionMeta(s)
	}
	return err
}

func (m *Manager) setConfig(ctx context.Context, s *sessState, configID, value string) error {
	s.mu.Lock()
	kimiID := s.session.KimiSessionID
	isBool := optionIsBoolean(s.configOptions, configID)
	s.mu.Unlock()
	params := map[string]any{"sessionId": kimiID, "configId": configID}
	if isBool {
		params["type"] = "boolean"
		params["value"] = value == "true"
	} else {
		params["value"] = value
	}
	var res struct {
		ConfigOptions []map[string]any `json:"configOptions"`
	}
	err := m.acp.Call(ctx, "session/set_config_option", params, &res)
	if err == nil {
		s.mu.Lock()
		if len(res.ConfigOptions) > 0 {
			s.configOptions = res.ConfigOptions
			syncOptionsFromConfig(s.session, res.ConfigOptions)
		}
		if s.session.Options == nil {
			s.session.Options = map[string]string{}
		}
		s.session.Options[configID] = value
		if configID == "model" {
			s.session.Model = value
		}
		optsCopy := copyStringMap(s.session.Options)
		s.mu.Unlock()
		if configID == "model" {
			_ = m.st.UpdateSessionMeta(s.id, nil, nil, &value)
		}
		_ = m.st.SaveSessionOptions(s.id, optsCopy)
		m.broadcastSessionMeta(s)
	}
	return err
}

func syncOptionsFromConfig(sess *store.Session, configOptions []map[string]any) {
	if sess.Options == nil {
		sess.Options = map[string]string{}
	}
	for _, o := range configOptions {
		id, _ := o["id"].(string)
		cv, _ := o["currentValue"].(string)
		if id != "" && cv != "" {
			sess.Options[id] = cv
		}
	}
}

func optionIsBoolean(opts []map[string]any, id string) bool {
	for _, o := range opts {
		if o["id"] == id {
			return o["type"] == "boolean"
		}
	}
	return false
}

func copyStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func copyOptionsSlice(in []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, o := range in {
		out = append(out, copyMap(o))
	}
	return out
}

func overlayOptions(opts []map[string]any, desired map[string]string) []map[string]any {
	out := copyOptionsSlice(opts)
	for _, o := range out {
		id, _ := o["id"].(string)
		if v, ok := desired[id]; ok && v != "" {
			o["currentValue"] = v
		}
	}
	return out
}

func (m *Manager) getMCPURL() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mcpURL
}

func (m *Manager) Send(sessionID, text string) error {
	s, err := m.getState(sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.session.Harness != "kimi-code" {
		h := s.session.Harness
		s.mu.Unlock()
		return fmt.Errorf("harness %q is not implemented (only kimi-code is available)", h)
	}
	if s.running {
		s.mu.Unlock()
		return errors.New("session is already running")
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	err = m.ensureACPSession(ctx, s)
	cancel()
	if err != nil {
		m.broadcast(WSEvent{Type: "status", SessionID: s.id, Status: "error", Error: err.Error()})
		return err
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("session is already running")
	}
	seq := s.nextSeq
	s.nextSeq++
	s.items[seq] = map[string]any{"text": text, "_kind": "user"}
	s.curTextSeq = 0
	s.curThSeq = 0
	s.running = true
	s.lastRunErr = ""
	runCtx, runCancel := context.WithCancel(context.Background())
	s.cancelRun = runCancel
	s.mu.Unlock()

	_ = m.st.UpsertEvent(s.id, seq, "user", map[string]any{"text": text})
	_ = m.st.TouchSession(s.id)
	m.broadcast(WSEvent{Type: "item", SessionID: s.id, Item: map[string]any{"seq": seq, "kind": "user", "text": text}})
	m.broadcast(WSEvent{Type: "status", SessionID: s.id, Status: "running"})

	s.mu.Lock()
	kimiID := s.session.KimiSessionID
	s.mu.Unlock()

	go func() {
		var res struct {
			StopReason string `json:"stopReason"`
		}
		err := m.acp.Call(runCtx, "session/prompt", map[string]any{
			"sessionId": kimiID,
			"prompt":    []map[string]any{{"type": "text", "text": text}},
		}, &res)
		runCancel()

		s.mu.Lock()
		s.running = false
		s.cancelRun = nil
		s.curTextSeq = 0
		s.curThSeq = 0
		errMsg := ""
		status := "idle"
		if err != nil {
			if runCtx.Err() == context.Canceled {
				status = "cancelled"
			} else {
				status = "error"
				errMsg = err.Error()
			}
		}
		dirty := s.collectDirtyLocked()
		s.mu.Unlock()

		for _, d := range dirty {
			_ = m.st.UpsertEvent(s.id, d.seq, d.kind, d.payload)
		}
		_ = m.st.TouchSession(s.id)
		m.broadcastSessionMeta(s)
		m.broadcast(WSEvent{Type: "status", SessionID: s.id, Status: status, Error: errMsg, Payload: map[string]any{"stopReason": res.StopReason}})
	}()
	return nil
}

func (m *Manager) Cancel(sessionID string) error {
	s, err := m.getState(sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	cancel := s.cancelRun
	s.running = false
	s.curTextSeq = 0
	s.curThSeq = 0
	kimiID := s.session.KimiSessionID
	procs := make([]*termState, 0, len(s.terminals))
	for _, t := range s.terminals {
		procs = append(procs, t)
	}
	perms := s.pendingPerms
	s.pendingPerms = make(map[string]chan string)
	permIDs := make([]string, 0, len(s.permInfos))
	for id := range s.permInfos {
		permIDs = append(permIDs, id)
	}
	s.permInfos = make(map[string]map[string]any)
	dirty := s.collectDirtyLocked()
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if kimiID != "" {
		_ = m.acp.Notify("session/cancel", map[string]any{"sessionId": kimiID})
	}
	for _, t := range procs {
		t.proc.Kill()
	}
	for _, ch := range perms {
		select {
		case ch <- "":
		default:
		}
	}
	for _, pid := range permIDs {
		m.broadcast(WSEvent{Type: "permission_resolved", SessionID: s.id, Payload: map[string]any{"requestId": pid}})
	}
	for _, d := range dirty {
		_ = m.st.UpsertEvent(s.id, d.seq, d.kind, d.payload)
	}
	m.broadcast(WSEvent{Type: "status", SessionID: s.id, Status: "idle"})
	return nil
}

func (m *Manager) SetSessionConfig(ctx context.Context, sessionID, configID, value string) error {
	s, err := m.getState(sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.session.Harness != "kimi-code" {
		s.mu.Unlock()
		return fmt.Errorf("harness %q is not supported yet", s.session.Harness)
	}
	if s.session.Options == nil {
		s.session.Options = map[string]string{}
	}
	s.session.Options[configID] = value
	if configID == "mode" {
		s.session.Mode = value
	}
	if configID == "model" {
		s.session.Model = value
	}
	initialized := s.initializedGen != 0 && s.initializedGen == m.acp.Generation() && s.session.KimiSessionID != ""
	optsCopy := copyStringMap(s.session.Options)
	s.mu.Unlock()

	_ = m.st.SaveSessionOptions(s.id, optsCopy)
	if configID == "mode" {
		_ = m.st.UpdateSessionMeta(s.id, nil, &value, nil)
	} else if configID == "model" {
		_ = m.st.UpdateSessionMeta(s.id, nil, nil, &value)
	}

	s.mu.Lock()
	s.configOptions = overlayOptions(s.configOptions, map[string]string{configID: value})
	s.mu.Unlock()
	m.broadcastSessionMeta(s)

	if !initialized {
		// Persisted; will be applied via session/set_config_option once session is created on first prompt.
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if configID == "mode" {
		return m.setMode(cctx, s, value)
	}
	return m.setConfig(cctx, s, configID, value)
}

func (m *Manager) ensureCatalogOptions(ctx context.Context) ([]map[string]any, map[string]any, []map[string]any, error) {
	m.catalogMu.Lock()
	defer m.catalogMu.Unlock()

	gen, err := m.acp.EnsureStarted(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	if m.catalogGen == gen && len(m.catalogOptions) > 0 {
		return copyOptionsSlice(m.catalogOptions), m.catalogModes, m.catalogCmds, nil
	}
	dir := filepath.Join(m.cfg.DataDir, "catalog-workspace")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, nil, err
	}
	var res struct {
		SessionID     string           `json:"sessionId"`
		Modes         map[string]any   `json:"modes"`
		ConfigOptions []map[string]any `json:"configOptions"`
	}
	if err := m.acp.Call(ctx, "session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}, &res); err != nil {
		return nil, nil, nil, err
	}
	m.catalogGen = gen
	m.catalogOptions = res.ConfigOptions
	m.catalogModes = res.Modes
	// Slash commands arrive via available_commands_update notification right after session/new
	deadline := time.Now().Add(2 * time.Second)
	for len(m.catalogCmds) == 0 && time.Now().Before(deadline) {
		m.catalogMu.Unlock()
		time.Sleep(50 * time.Millisecond)
		m.catalogMu.Lock()
	}
	if res.SessionID != "" {
		sid := res.SessionID
		go func() {
			cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.acp.Call(cctx, "session/close", map[string]any{"sessionId": sid}, nil)
		}()
	}
	return copyOptionsSlice(m.catalogOptions), m.catalogModes, m.catalogCmds, nil
}

func (m *Manager) RespondPermission(requestID, optionID string) error {
	m.mu.Lock()
	var found *sessState
	for _, s := range m.states {
		s.mu.Lock()
		if ch, ok := s.pendingPerms[requestID]; ok {
			delete(s.pendingPerms, requestID)
			delete(s.permInfos, requestID)
			found = s
			s.mu.Unlock()
			select {
			case ch <- optionID:
			default:
			}
			m.broadcast(WSEvent{Type: "permission_resolved", SessionID: found.id, Payload: map[string]any{"requestId": requestID}})
			m.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
	}
	m.mu.Unlock()
	return errors.New("permission request not found (may already be answered)")
}

func (m *Manager) SessionRuntimeInfo(sessionID string) (map[string]any, error) {
	s, err := m.getState(sessionID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	needCatalog := len(s.configOptions) == 0
	s.mu.Unlock()

	var catalogOpts []map[string]any
	var catalogModes map[string]any
	var catalogErr string
	if needCatalog {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		catalogOpts, catalogModes, _, err = m.ensureCatalogOptions(ctx)
		cancel()
		if err != nil {
			catalogErr = err.Error()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	perms := make([]map[string]any, 0, len(s.permInfos))
	for _, p := range s.permInfos {
		perms = append(perms, p)
	}
	opts := s.configOptions
	if len(opts) == 0 {
		opts = catalogOpts
	}
	opts = overlayOptions(opts, desiredOptions(s.session))
	modes := s.modes
	if modes == nil {
		modes = catalogModes
	}
	cmds := s.commands
	if len(cmds) == 0 {
		m.catalogMu.Lock()
		cmds = m.catalogCmds
		m.catalogMu.Unlock()
	}
	if cmds == nil {
		cmds = []map[string]any{}
	}
	return map[string]any{
		"running":        s.running,
		"config_options": opts,
		"modes":          modes,
		"commands":       cmds,
		"permissions":    perms,
		"harness":        s.session.Harness,
		"catalog_error":  catalogErr,
		"kimi_bin":       m.cfg.KimiBin,
	}, nil
}

type dirtyItem struct {
	seq     int64
	kind    string
	payload map[string]any
}

func (s *sessState) collectDirtyLocked() []dirtyItem {
	var out []dirtyItem
	for seq := range s.dirty {
		p, ok := s.items[seq]
		if !ok {
			continue
		}
		// shallow copy so DB marshal is race-free against stream mutations
		cp := make(map[string]any, len(p)+1)
		for k, v := range p {
			cp[k] = v
		}
		kind, _ := p["_kind"].(string)
		delete(cp, "_kind")
		out = append(out, dirtyItem{seq: seq, kind: kind, payload: cp})
		delete(s.dirty, seq)
	}
	return out
}
