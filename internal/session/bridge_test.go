package session

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"slipterm/internal/config"
	"slipterm/internal/mcp"
	"slipterm/internal/sshexec"
	"slipterm/internal/sshexec/sshtest"
	"slipterm/internal/store"
)

const mockACPJS = `
const readline = require('node:readline');
const rl = readline.createInterface({ input: process.stdin });
let nextId = 100;
const pending = new Map();
let mcpUrl = '';
const sessionId = 'mock-kimi-1';

function send(obj) { process.stdout.write(JSON.stringify(obj) + '\n'); }
function request(method, params) {
  return new Promise((resolve, reject) => {
    const id = nextId++;
    pending.set(id, { resolve, reject });
    send({ jsonrpc: '2.0', id, method, params });
  });
}
function notify(method, params) { send({ jsonrpc: '2.0', method, params }); }

async function mcpCall(tool, args) {
  const res = await fetch(mcpUrl, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Accept': 'application/json, text/event-stream' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: tool, arguments: args } }),
  });
  const j = await res.json();
  return j.result.content[0].text;
}

rl.on('line', async (line) => {
  if (!line.trim()) return;
  let msg;
  try { msg = JSON.parse(line); } catch { return; }
  if (msg.method && msg.id !== undefined) {
    try {
      if (msg.method === 'initialize') {
        send({ jsonrpc: '2.0', id: msg.id, result: { protocolVersion: 1, agentCapabilities: {} } });
      } else if (msg.method === 'session/new') {
        mcpUrl = (msg.params.mcpServers && msg.params.mcpServers[0]) ? msg.params.mcpServers[0].url : '';
        if (process.env.CALLS_LOG) require('fs').appendFileSync(process.env.CALLS_LOG, 'new\n');
        const allOpts = [
          {type:'select', id:'model', name:'Model', currentValue:'m1', options:[{value:'m1',name:'M1'},{value:'m2',name:'M2'}]},
          {type:'select', id:'thinking', name:'Thinking', currentValue:'high', options:[{value:'low',name:'Thinking Low'},{value:'high',name:'Thinking High'},{value:'max',name:'Thinking Max'}]},
          {type:'select', id:'mode', name:'Mode', currentValue:'default', options:[{value:'default',name:'Default'},{value:'auto',name:'Auto'}]}
        ];
        send({ jsonrpc: '2.0', id: msg.id, result: { sessionId, modes: { currentModeId: 'default', availableModes: [{id:'default',name:'Default'},{id:'auto',name:'Auto'}] }, configOptions: allOpts } });
        notify('session/update', { sessionId, update: { sessionUpdate: 'available_commands_update', availableCommands: [{name:'compact', description:'Compact context'},{name:'status', description:'Show status'}] } });
      } else if (msg.method === 'session/resume' || msg.method === 'session/load') {
        mcpUrl = (msg.params.mcpServers && msg.params.mcpServers[0]) ? msg.params.mcpServers[0].url : '';
        send({ jsonrpc: '2.0', id: msg.id, result: { sessionId: msg.params.sessionId, configOptions: [] } });
      } else if (msg.method === 'session/set_config_option' || msg.method === 'session/set_mode') {
        if (process.env.CALLS_LOG) require('fs').appendFileSync(process.env.CALLS_LOG, 'set:' + (msg.params.configId || 'mode') + '=' + msg.params.value + '\n');
        send({ jsonrpc: '2.0', id: msg.id, result: { configOptions: [] } });
      } else if (msg.method === 'session/prompt') {
        if (process.env.CALLS_LOG) require('fs').appendFileSync(process.env.CALLS_LOG, 'prompt\n');
        const sid = msg.params.sessionId;
        // 1. Terminal exec via SSH
        const ct = await request('terminal/create', { sessionId: sid, command: 'bash', args: ['-c', 'pwd; cat marker.txt'], env: [{name:'NO_COLOR',value:'1'}] });
        const we = await request('terminal/wait_for_exit', { sessionId: sid, terminalId: ct.terminalId });
        const to = await request('terminal/output', { sessionId: sid, terminalId: ct.terminalId });
        await request('terminal/release', { sessionId: sid, terminalId: ct.terminalId });

        // 2. FS write & read via SFTP (relative path must resolve to project root)
        await request('fs/write_text_file', { sessionId: sid, path: 'created.txt', content: 'CREATED_REMOTE_CONTENT' });
        const rf = await request('fs/read_text_file', { sessionId: sid, path: 'created.txt' });

        // 3. Permission guard for Glob (should be denied automatically by manager)
        const perm = await request('session/request_permission', { sessionId: sid, toolCall: { title: 'Glob', toolCallId: 'tc-glob' }, options: [{ optionId: 'allow-1', name: 'Allow', kind: 'allow_once' }, { optionId: 'deny-1', name: 'Deny', kind: 'reject_once' }] });

        // 4. MCP tool over HTTP -> SSH
        const mcpRes = await mcpCall('ssh_grep', { pattern: 'UNIQUE_TOKEN' });

        // 5. Emit tool_call + chunks
        notify('session/update', { sessionId: sid, update: { sessionUpdate: 'tool_call', toolCallId: 'tc-1', title: 'Bash: check', status: 'completed', rawInput: { command: 'cat marker.txt' }, content: [{ type: 'content', content: { type: 'text', text: to.output } }] } });
        notify('session/update', { sessionId: sid, update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'EXIT=' + we.exitCode + ' OUT=' } } });
        notify('session/update', { sessionId: sid, update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: to.output.trim() + ' READ=' + rf.content.trim() + ' PERM=' + (perm.outcome.optionId || perm.outcome.outcome) + ' MCP=' + mcpRes.trim().split('\n').length } } });

        send({ jsonrpc: '2.0', id: msg.id, result: { stopReason: 'end_turn' } });
      }
    } catch (e) {
      send({ jsonrpc: '2.0', id: msg.id, error: { code: -32000, message: String(e) } });
    }
    return;
  }
  if (msg.id !== undefined && pending.has(msg.id)) {
    const p = pending.get(msg.id); pending.delete(msg.id);
    if (msg.error) p.reject(new Error(msg.error.message)); else p.resolve(msg.result);
  }
});
`

func TestBridgeWithMockKimiOverSSH(t *testing.T) {
	ts, err := sshtest.Start(sshtest.Options{Password: "bridge-pass"})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()

	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "remote-proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(projDir, "marker.txt"), []byte("HELLO_UNIQUE_TOKEN_42\n"), 0o644)

	// Wrapper script so acp.Client's "acp" argument becomes an argument to node script
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(tmp, "mock-kimi.cjs")
	os.WriteFile(scriptPath, []byte(mockACPJS), 0o755)
	wrapper := filepath.Join(tmp, "kimi-wrapper.sh")
	os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \""+nodeBin+"\" \""+scriptPath+"\" \"$@\"\n"), 0o755)

	st, err := store.Open(filepath.Join(tmp, "db.sqlite"), []byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv, _ := st.CreateServer(&store.ServerInput{Name: "mock", Host: "127.0.0.1", Port: ts.Port(), Username: "u", AuthType: "password", Password: "bridge-pass"})
	proj, _ := st.CreateProject(srv.ID, "proj", projDir)
	sess, _ := st.CreateSession(proj.ID, "ctx 1")

	cfg := &config.Config{DataDir: tmp, KimiBin: wrapper}
	pool := sshexec.NewPool(func(string) (sshexec.Credentials, error) {
		saved, _ := st.GetServer(srv.ID)
		return sshexec.Credentials{Host: saved.Host, Port: saved.Port, Username: saved.Username, AuthType: "password", Password: saved.Password}, nil
	}, nil)

	mgr := NewManager(st, pool, cfg)
	defer mgr.Close()

	mcpSrv := mcp.New(pool, func(token string) (mcp.Target, bool) {
		serverID, projectPath, localPrefix, ok := mgr.ResolveToken(token)
		if !ok {
			return mcp.Target{}, false
		}
		return mcp.Target{ServerID: serverID, ProjectPath: projectPath, LocalPrefix: localPrefix}, true
	})
	hs := httptest.NewServer(mcpSrv)
	defer hs.Close()
	mgr.SetMCPBaseURL(hs.URL)

	events, unsub := mgr.Subscribe(256)
	defer unsub()

	if err := mgr.Send(sess.ID, "Выполни проверку"); err != nil {
		t.Fatalf("send failed: %v", err)
	}

	deadline := time.After(20 * time.Second)
	done := false
	for !done {
		select {
		case ev := <-events:
			if ev.Type == "status" && ev.SessionID == sess.ID && (ev.Status == "idle" || ev.Status == "error") {
				if ev.Status == "error" {
					t.Fatalf("run errored: %s", ev.Error)
				}
				done = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for mock prompt completion")
		}
	}

	// Allow final DB flush
	time.Sleep(400 * time.Millisecond)
	evs, err := st.ListEvents(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var assistantText string
	toolCount := 0
	for _, e := range evs {
		if e.Kind == "assistant" {
			var m map[string]string
			_ = json.Unmarshal(e.Payload, &m)
			assistantText += m["text"]
		}
		if e.Kind == "tool" {
			toolCount++
		}
	}
	if !strings.Contains(assistantText, "EXIT=0") || !strings.Contains(assistantText, "HELLO_UNIQUE_TOKEN_42") ||
		!strings.Contains(assistantText, "READ=CREATED_REMOTE_CONTENT") || !strings.Contains(assistantText, "PERM=deny-1") ||
		!strings.Contains(assistantText, "MCP=1") {
		t.Fatalf("unexpected assistant summary: %q (all events: %d)", assistantText, len(evs))
	}
	if toolCount != 1 {
		t.Fatalf("expected 1 persisted tool item, got %d", toolCount)
	}

	updatedSess, _ := st.GetSession(sess.ID)
	if updatedSess.KimiSessionID != "mock-kimi-1" {
		t.Fatalf("expected kimi_session_id persisted, got %q", updatedSess.KimiSessionID)
	}
	if _, err := os.Stat(filepath.Join(projDir, "created.txt")); err != nil {
		t.Fatalf("file was not created on remote fs: %v; assistant=%q", err, assistantText)
	}
}

func TestOptionsBeforeFirstPrompt(t *testing.T) {
	ts, err := sshtest.Start(sshtest.Options{Password: "bridge-pass"})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()

	tmp := t.TempDir()
	projDir := filepath.Join(tmp, "remote-proj")
	os.MkdirAll(projDir, 0o755)
	os.WriteFile(filepath.Join(projDir, "marker.txt"), []byte("HELLO_UNIQUE_TOKEN_42\n"), 0o644)

	nodeBin, _ := exec.LookPath("node")
	scriptPath := filepath.Join(tmp, "mock-kimi.cjs")
	os.WriteFile(scriptPath, []byte(mockACPJS), 0o755)
	wrapper := filepath.Join(tmp, "kimi-wrapper.sh")
	os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \""+nodeBin+"\" \""+scriptPath+"\" \"$@\"\n"), 0o755)
	callsLog := filepath.Join(tmp, "calls.log")
	t.Setenv("CALLS_LOG", callsLog)

	st, err := store.Open(filepath.Join(tmp, "db.sqlite"), []byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv, _ := st.CreateServer(&store.ServerInput{Name: "mock", Host: "127.0.0.1", Port: ts.Port(), Username: "u", AuthType: "password", Password: "bridge-pass"})
	proj, _ := st.CreateProject(srv.ID, "proj", projDir)
	sess, _ := st.CreateSession(proj.ID, "opts", "kimi-code")
	if sess.Harness != "kimi-code" {
		t.Fatalf("expected harness kimi-code, got %s", sess.Harness)
	}

	cfg := &config.Config{DataDir: tmp, KimiBin: wrapper}
	pool := sshexec.NewPool(func(string) (sshexec.Credentials, error) {
		saved, _ := st.GetServer(srv.ID)
		return sshexec.Credentials{Host: saved.Host, Port: saved.Port, Username: saved.Username, AuthType: "password", Password: saved.Password}, nil
	}, nil)

	mgr := NewManager(st, pool, cfg)
	defer mgr.Close()
	mcpSrv := mcp.New(pool, func(token string) (mcp.Target, bool) {
		serverID, projectPath, localPrefix, ok := mgr.ResolveToken(token)
		if !ok {
			return mcp.Target{}, false
		}
		return mcp.Target{ServerID: serverID, ProjectPath: projectPath, LocalPrefix: localPrefix}, true
	})
	hs := httptest.NewServer(mcpSrv)
	defer hs.Close()
	mgr.SetMCPBaseURL(hs.URL)

	// Runtime info before first message must provide full model/thinking/mode catalog
	info, err := mgr.SessionRuntimeInfo(sess.ID)
	if err != nil {
		t.Fatalf("runtime info: %v", err)
	}
	opts, _ := info["config_options"].([]map[string]any)
	ids := map[string]bool{}
	for _, o := range opts {
		ids[o["id"].(string)] = true
	}
	if !ids["model"] || !ids["thinking"] || !ids["mode"] {
		t.Fatalf("expected model, thinking and mode config options, got %+v", opts)
	}
	cmds, _ := info["commands"].([]map[string]any)
	if len(cmds) < 2 {
		t.Fatalf("expected slash commands from available_commands_update, got %+v", cmds)
	}

	events, unsub := mgr.Subscribe(256)
	defer unsub()

	// Choose options BEFORE session is initialized in Kimi
	ctx := context.Background()
	for _, kv := range [][2]string{{"model", "m2"}, {"thinking", "max"}, {"mode", "auto"}} {
		if err := mgr.SetSessionConfig(ctx, sess.ID, kv[0], kv[1]); err != nil {
			t.Fatalf("set config %s: %v", kv[0], err)
		}
	}
	info2, _ := mgr.SessionRuntimeInfo(sess.ID)
	for _, o := range info2["config_options"].([]map[string]any) {
		id := o["id"].(string)
		cv := o["currentValue"].(string)
		if (id == "model" && cv != "m2") || (id == "thinking" && cv != "max") || (id == "mode" && cv != "auto") {
			t.Fatalf("currentValue not overlaid for %s: got %s", id, cv)
		}
	}

	// Re-read from DB to ensure options persisted across manager state
	freshSess, _ := st.GetSession(sess.ID)
	if freshSess.Options["model"] != "m2" || freshSess.Options["thinking"] != "max" || freshSess.Options["mode"] != "auto" {
		t.Fatalf("persisted options mismatch: %+v", freshSess.Options)
	}

	if err := mgr.Send(sess.ID, "проверка"); err != nil {
		t.Fatalf("send: %v", err)
	}
	timeout := time.After(20 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Type == "status" && ev.SessionID == sess.ID && ev.Status != "running" {
				if ev.Status != "idle" {
					t.Fatalf("run failed: %s", ev.Error)
				}
				goto done
			}
		case <-timeout:
			t.Fatal("timeout waiting run")
		}
	}

done:
	time.Sleep(300 * time.Millisecond)
	logBytes, _ := os.ReadFile(callsLog)
	lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
	promptIdx := -1
	seenSets := map[string]int{}
	for i, l := range lines {
		if l == "prompt" && promptIdx == -1 {
			promptIdx = i
		}
		if strings.HasPrefix(l, "set:") {
			seenSets[strings.TrimPrefix(l, "set:")] = i
		}
	}
	for _, want := range []string{"model=m2", "thinking=max", "mode=auto"} {
		idx, ok := seenSets[want]
		if !ok || promptIdx == -1 || idx > promptIdx {
			t.Fatalf("expected set_config_option %s before prompt; lines=%v", want, lines)
		}
	}
}
