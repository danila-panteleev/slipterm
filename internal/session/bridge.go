package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"slipterm/internal/acp"
	"slipterm/internal/sshexec"
)

func rpcErr(code int, format string, args ...any) *acp.RPCError {
	return &acp.RPCError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func (m *Manager) stateByKimiID(kimiID string) *sessState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byKimiID[kimiID]
}

func (m *Manager) HandleAgentRequest(ctx context.Context, method string, params json.RawMessage) (any, *acp.RPCError) {
	switch method {
	case "fs/read_text_file":
		var p struct {
			SessionID string `json:"sessionId"`
			Path      string `json:"path"`
			Line      *int   `json:"line"`
			Limit     *int   `json:"limit"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, rpcErr(-32602, "invalid fs/read_text_file params")
		}
		s := m.stateByKimiID(p.SessionID)
		if s == nil {
			return nil, rpcErr(-32004, "unknown session %s", p.SessionID)
		}
		s.mu.Lock()
		serverID := s.serverID
		remotePath := m.mapPath(s, p.Path)
		s.mu.Unlock()

		content, err := sshexec.ReadRemoteFile(ctx, m.pool, serverID, remotePath)
		if err != nil {
			return nil, rpcErr(-32000, "remote read %s: %v", remotePath, err)
		}
		if p.Line != nil || p.Limit != nil {
			lines := strings.Split(content, "\n")
			start := 0
			if p.Line != nil && *p.Line > 1 {
				start = *p.Line - 1
			}
			if start > len(lines) {
				start = len(lines)
			}
			end := len(lines)
			if p.Limit != nil && *p.Limit >= 0 && start+*p.Limit < end {
				end = start + *p.Limit
			}
			content = strings.Join(lines[start:end], "\n")
		}
		return map[string]any{"content": content}, nil

	case "fs/write_text_file":
		var p struct {
			SessionID string `json:"sessionId"`
			Path      string `json:"path"`
			Content   string `json:"content"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, rpcErr(-32602, "invalid fs/write_text_file params")
		}
		s := m.stateByKimiID(p.SessionID)
		if s == nil {
			return nil, rpcErr(-32004, "unknown session %s", p.SessionID)
		}
		s.mu.Lock()
		serverID := s.serverID
		remotePath := m.mapPath(s, p.Path)
		s.mu.Unlock()

		if err := sshexec.WriteRemoteFile(ctx, m.pool, serverID, remotePath, p.Content); err != nil {
			return nil, rpcErr(-32000, "remote write %s: %v", remotePath, err)
		}
		return map[string]any{}, nil

	case "terminal/create":
		var p struct {
			SessionID       string `json:"sessionId"`
			Command         string `json:"command"`
			Args            []string `json:"args"`
			Env             []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"env"`
			Cwd             *string `json:"cwd"`
			OutputByteLimit *int    `json:"outputByteLimit"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, rpcErr(-32602, "invalid terminal/create params")
		}
		s := m.stateByKimiID(p.SessionID)
		if s == nil {
			return nil, rpcErr(-32004, "unknown session %s", p.SessionID)
		}
		s.mu.Lock()
		serverID := s.serverID
		cwd := s.projectPath
		s.mu.Unlock()
		if p.Cwd != nil && *p.Cwd != "" {
			s.mu.Lock()
			cwd = m.mapPath(s, *p.Cwd)
			s.mu.Unlock()
		}
		env := make([]string, 0, len(p.Env))
		for _, kv := range p.Env {
			env = append(env, kv.Name+"="+kv.Value)
		}
		limit := 4 << 20
		if p.OutputByteLimit != nil && *p.OutputByteLimit > 0 {
			limit = *p.OutputByteLimit
		}

		cli, err := m.pool.Get(context.Background(), serverID)
		if err != nil {
			return nil, rpcErr(-32000, "ssh connect: %v", err)
		}
		// Use Background ctx: process lifetime is controlled by terminal/kill, wait_for_exit or session/cancel.
		proc, err := sshexec.StartRemoteProcess(context.Background(), cli, "", p.Command, p.Args, cwd, env, limit)
		if err != nil {
			return nil, rpcErr(-32000, "remote exec start: %v", err)
		}
		termID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		s.mu.Lock()
		s.terminals[termID] = &termState{id: termID, proc: proc}
		s.mu.Unlock()
		return map[string]any{"terminalId": termID}, nil

	case "terminal/output":
		t, rerr := m.getTerminal(params)
		if rerr != nil {
			return nil, rerr
		}
		out, trunc := t.proc.Output()
		code, sig := t.proc.ExitStatus()
		resp := map[string]any{
			"output":    out,
			"truncated": trunc,
		}
		if code != nil {
			st := map[string]any{"exitCode": *code}
			if sig != "" {
				st["signal"] = sig
			}
			resp["exitStatus"] = st
		}
		return resp, nil

	case "terminal/wait_for_exit":
		t, rerr := m.getTerminal(params)
		if rerr != nil {
			return nil, rerr
		}
		code, sig := t.proc.Wait(ctx)
		resp := map[string]any{"exitCode": code}
		if sig != "" {
			resp["signal"] = sig
		}
		return resp, nil

	case "terminal/kill":
		t, rerr := m.getTerminal(params)
		if rerr != nil {
			return nil, rerr
		}
		t.proc.Kill()
		return map[string]any{}, nil

	case "terminal/release":
		var p struct {
			SessionID  string `json:"sessionId"`
			TerminalID string `json:"terminalId"`
		}
		_ = json.Unmarshal(params, &p)
		t, rerr := m.getTerminal(params)
		if rerr != nil {
			return map[string]any{}, nil
		}
		t.proc.Close()
		m.mu.Lock()
		for _, st := range m.states {
			st.mu.Lock()
			delete(st.terminals, t.id)
			st.mu.Unlock()
		}
		m.mu.Unlock()
		return map[string]any{}, nil

	case "session/request_permission":
		return m.handlePermission(ctx, params)
	}

	return nil, rpcErr(-32601, "unsupported client method: %s", method)
}

func (m *Manager) getTerminal(params json.RawMessage) (*termState, *acp.RPCError) {
	var p struct {
		SessionID  string `json:"sessionId"`
		TerminalID string `json:"terminalId"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid terminal params")
	}
	if s := m.stateByKimiID(p.SessionID); s != nil {
		s.mu.Lock()
		t := s.terminals[p.TerminalID]
		s.mu.Unlock()
		if t != nil {
			return t, nil
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.states {
		s.mu.Lock()
		t := s.terminals[p.TerminalID]
		s.mu.Unlock()
		if t != nil {
			return t, nil
		}
	}
	return nil, rpcErr(-32004, "terminal %s not found", p.TerminalID)
}

func (m *Manager) handlePermission(ctx context.Context, params json.RawMessage) (any, *acp.RPCError) {
	var p struct {
		SessionID string         `json:"sessionId"`
		ToolCall  map[string]any `json:"toolCall"`
		Options   []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, rpcErr(-32602, "invalid permission params")
	}
	s := m.stateByKimiID(p.SessionID)
	if s == nil {
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}

	title, _ := p.ToolCall["title"].(string)
	upperTitle := strings.ToUpper(strings.TrimSpace(title))
	isSearchTool := title == "Glob" || title == "Grep" || strings.HasPrefix(upperTitle, "GLOB:") || strings.HasPrefix(upperTitle, "GREP:")
	if isSearchTool {
		for _, o := range p.Options {
			if strings.HasPrefix(o.Kind, "reject") {
				return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": o.OptionID}}, nil
			}
		}
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}

	reqID := uuid.NewString()
	ch := make(chan string, 1)
	permInfo := map[string]any{
		"requestId": reqID,
		"toolCall":  p.ToolCall,
		"options":   p.Options,
	}
	s.mu.Lock()
	s.pendingPerms[reqID] = ch
	s.permInfos[reqID] = permInfo
	s.mu.Unlock()

	m.broadcast(WSEvent{Type: "permission_request", SessionID: s.id, Payload: permInfo})

	select {
	case optID := <-ch:
		if optID == "" {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optID}}, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pendingPerms, reqID)
		delete(s.permInfos, reqID)
		s.mu.Unlock()
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
	}
}

func (m *Manager) HandleAgentNotification(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var p struct {
		SessionID string         `json:"sessionId"`
		Update    map[string]any `json:"update"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	kind, _ := p.Update["sessionUpdate"].(string)
	if kind == "available_commands_update" {
		cmds := toMapSlice(p.Update["availableCommands"])
		m.catalogMu.Lock()
		m.catalogCmds = cmds
		m.catalogMu.Unlock()
		if s := m.stateByKimiID(p.SessionID); s != nil {
			s.mu.Lock()
			s.commands = cmds
			s.mu.Unlock()
			m.broadcastSessionMeta(s)
		}
		return
	}
	s := m.stateByKimiID(p.SessionID)
	if s == nil {
		return
	}

	switch kind {
	case "agent_message_chunk":
		text := extractContentText(p.Update["content"])
		if text != "" {
			m.appendSegment(s, "assistant", text)
		}
	case "agent_thought_chunk":
		text := extractContentText(p.Update["content"])
		if text != "" {
			m.appendSegment(s, "thought", text)
		}
	case "tool_call", "tool_call_update":
		m.upsertToolCall(s, p.Update)
	case "plan":
		s.mu.Lock()
		if s.planSeq == 0 {
			s.planSeq = s.nextSeq
			s.nextSeq++
		}
		cp := copyMap(p.Update)
		cp["entries"] = p.Update["entries"]
		cp["_kind"] = "plan"
		s.items[s.planSeq] = cp
		s.dirty[s.planSeq] = true
		seq := s.planSeq
		s.mu.Unlock()
		flat := copyMap(p.Update)
		flat["seq"] = seq
		flat["kind"] = "plan"
		m.broadcast(WSEvent{Type: "item", SessionID: s.id, Item: flat})
	case "current_mode_update":
		if modeID, ok := p.Update["currentModeId"].(string); ok && modeID != "" {
			s.mu.Lock()
			s.session.Mode = modeID
			if s.session.Options == nil {
				s.session.Options = map[string]string{}
			}
			s.session.Options["mode"] = modeID
			optsCopy := copyStringMap(s.session.Options)
			s.mu.Unlock()
			_ = m.st.UpdateSessionMeta(s.id, nil, &modeID, nil)
			_ = m.st.SaveSessionOptions(s.id, optsCopy)
			m.broadcastSessionMeta(s)
		}
	case "config_option_update":
		s.mu.Lock()
		var optsCopy map[string]string
		if co, ok := p.Update["configOptions"].([]any); ok {
			s.configOptions = toMapSlice(co)
			syncOptionsFromConfig(s.session, s.configOptions)
			optsCopy = copyStringMap(s.session.Options)
		}
		s.mu.Unlock()
		if optsCopy != nil {
			_ = m.st.SaveSessionOptions(s.id, optsCopy)
		}
		m.broadcastSessionMeta(s)
	case "session_info_update":
		if title, ok := p.Update["title"].(string); ok && strings.TrimSpace(title) != "" {
			s.mu.Lock()
			curTitle := s.session.Title
			s.mu.Unlock()
			if title != curTitle {
				_ = m.st.UpdateSessionMeta(s.id, &title, nil, nil)
				m.broadcastSessionMeta(s)
			}
		}
	}
}

func (m *Manager) OnDisconnect(gen int64) {
	m.mu.Lock()
	states := make([]*sessState, 0, len(m.states))
	for _, s := range m.states {
		states = append(states, s)
	}
	m.mu.Unlock()
	for _, s := range states {
		s.mu.Lock()
		wasInit := s.initializedGen == gen
		running := s.running
		cancel := s.cancelRun
		procs := make([]*termState, 0, len(s.terminals))
		for _, t := range s.terminals {
			procs = append(procs, t)
		}
		if wasInit {
			s.initializedGen = 0
		}
		if running {
			s.running = false
			s.cancelRun = nil
		}
		s.curTextSeq = 0
		s.curThSeq = 0
		dirty := s.collectDirtyLocked()
		s.mu.Unlock()

		for _, t := range procs {
			t.proc.Kill()
		}
		for _, d := range dirty {
			_ = m.st.UpsertEvent(s.id, d.seq, d.kind, d.payload)
		}
		if running {
			if cancel != nil {
				cancel()
			}
			m.broadcast(WSEvent{Type: "status", SessionID: s.id, Status: "error", Error: "kimi acp process disconnected; will resume on next message"})
		}
	}
}

func (m *Manager) appendSegment(s *sessState, kind, text string) {
	s.mu.Lock()
	var seq int64
	if kind == "assistant" {
		s.curThSeq = 0
		if s.curTextSeq != 0 {
			seq = s.curTextSeq
		} else {
			seq = s.nextSeq
			s.nextSeq++
			s.curTextSeq = seq
		}
	} else {
		s.curTextSeq = 0
		if s.curThSeq != 0 {
			seq = s.curThSeq
		} else {
			seq = s.nextSeq
			s.nextSeq++
			s.curThSeq = seq
		}
	}
	cur, ok := s.items[seq]
	if !ok {
		cur = map[string]any{"text": ""}
	}
	cur["text"], _ = cur["text"].(string)
	cur["text"] = cur["text"].(string) + text
	cur["_kind"] = kind
	s.items[seq] = cur
	s.dirty[seq] = true
	newText := cur["text"].(string)
	s.mu.Unlock()

	m.broadcast(WSEvent{Type: "item", SessionID: s.id, Item: map[string]any{"seq": seq, "kind": kind, "text": newText}})
}

func (m *Manager) upsertToolCall(s *sessState, update map[string]any) {
	tcid, _ := update["toolCallId"].(string)
	if tcid == "" {
		return
	}
	s.mu.Lock()
	seq, exists := s.toolSeq[tcid]
	if !exists {
		seq = s.nextSeq
		s.nextSeq++
		s.toolSeq[tcid] = seq
	}
	s.curTextSeq = 0
	s.curThSeq = 0

	p := copyMap(s.items[seq])
	p["_kind"] = "tool"
	for _, k := range []string{"toolCallId", "title", "kind", "status", "rawInput", "locations", "content"} {
		if v, ok := update[k]; ok && v != nil {
			p[k] = v
		}
	}
	if _, ok := p["toolCallId"]; !ok {
		p["toolCallId"] = tcid
	}
	if content, ok := p["content"]; ok {
		p["outputText"] = extractToolContentText(content)
	}
	if raw, ok := p["rawInput"].(map[string]any); ok {
		if cmd, ok := raw["command"].(string); ok {
			p["command"] = cmd
		} else if fp, ok := raw["file_path"].(string); ok {
			p["file_path"] = fp
		} else if fp, ok := raw["path"].(string); ok {
			p["path"] = fp
		}
	}
	s.items[seq] = p
	s.dirty[seq] = true

	flat := copyMap(p)
	delete(flat, "_kind")
	flat["seq"] = seq
	flat["kind"] = "tool"
	s.mu.Unlock()

	m.broadcast(WSEvent{Type: "item", SessionID: s.id, Item: flat})
}

func (m *Manager) flushLoop() {
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for range t.C {
		m.mu.Lock()
		states := make([]*sessState, 0, len(m.states))
		for _, s := range m.states {
			states = append(states, s)
		}
		m.mu.Unlock()
		for _, s := range states {
			s.mu.Lock()
			dirty := s.collectDirtyLocked()
			s.mu.Unlock()
			for _, d := range dirty {
				if err := m.st.UpsertEvent(s.id, d.seq, d.kind, d.payload); err != nil && !errors.Is(err, context.Canceled) {
					s.mu.Lock()
					s.dirty[d.seq] = true
					s.mu.Unlock()
				}
			}
		}
	}
}

func (m *Manager) broadcastSessionMeta(s *sessState) {
	s.mu.Lock()
	cmds := s.commands
	if len(cmds) == 0 {
		m.catalogMu.Lock()
		cmds = m.catalogCmds
		m.catalogMu.Unlock()
	}
	info := map[string]any{
		"running":        s.running,
		"config_options": overlayOptions(s.configOptions, desiredOptions(s.session)),
		"modes":          s.modes,
		"commands":       cmds,
		"session":        s.session,
	}
	s.mu.Unlock()
	m.broadcast(WSEvent{Type: "meta", SessionID: s.id, Payload: info})
}

func (m *Manager) RemoveSessionState(sessionID string) {
	m.mu.Lock()
	s := m.states[sessionID]
	delete(m.states, sessionID)
	if s != nil {
		delete(m.tokens, s.mcpToken)
	}
	m.mu.Unlock()
	if s != nil {
		s.mu.Lock()
		for k, v := range m.byKimiID {
			if v == s {
				delete(m.byKimiID, k)
			}
		}
		s.mu.Unlock()
	}
}

func extractContentText(c any) string {
	m, ok := c.(map[string]any)
	if !ok {
		return ""
	}
	if t, ok := m["text"].(string); ok {
		return t
	}
	return ""
}

func extractToolContentText(c any) string {
	arr, ok := c.([]any)
	if !ok {
		return ""
	}
	var sb strings.Builder
	for _, item := range arr {
		im, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch im["type"] {
		case "content":
			if inner, ok := im["content"].(map[string]any); ok {
				if t, ok := inner["text"].(string); ok {
					sb.WriteString(t)
					if !strings.HasSuffix(t, "\n") {
						sb.WriteByte('\n')
					}
				}
			}
		case "diff":
			if p, ok := im["path"].(string); ok {
				sb.WriteString("[diff] " + p + "\n")
			}
			if nt, ok := im["newText"].(string); ok {
				sb.WriteString(nt)
				sb.WriteByte('\n')
			}
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func toMapSlice(v any) []map[string]any {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
