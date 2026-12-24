package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"slipterm/internal/sshexec"
)

type Target struct {
	ServerID    string
	ProjectPath string
	LocalPrefix string
}

type ResolveFunc func(token string) (Target, bool)

type Server struct {
	pool   *sshexec.Pool
	resolve ResolveFunc
}

func New(pool *sshexec.Pool, resolve ResolveFunc) *Server {
	return &Server{pool: pool, resolve: resolve}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Allow", "POST")
		http.Error(w, "SSE GET stream not supported", http.StatusMethodNotAllowed)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/mcp/"), "/")
	target, ok := s.resolve(token)
	if !ok {
		http.Error(w, "unknown session token", http.StatusUnauthorized)
		return
	}

	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPCError(w, nil, -32700, "parse error")
		return
	}

	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "slipterm-ssh", "version": "0.1.0"},
		})
	case "ping":
		writeRPCResult(w, req.ID, map[string]any{})
	case "tools/list":
		writeRPCResult(w, req.ID, map[string]any{"tools": toolDefinitions()})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeRPCError(w, req.ID, -32602, "invalid params")
			return
		}
		text, isErr := s.callTool(r.Context(), target, p.Name, p.Arguments)
		writeRPCResult(w, req.ID, map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": isErr,
		})
	default:
		writeRPCError(w, req.ID, -32601, "method not found")
	}
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": msg},
	})
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "ssh_glob",
			"description": "Search files by glob pattern on the REMOTE server over SSH (supports ** for recursive directories). Prefer this over built-in Glob.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern": map[string]any{"type": "string", "description": "Glob pattern, e.g. **/*.go or *.tsx"},
					"path":    map[string]any{"type": "string", "description": "Directory on the remote server to search in (defaults to project root)"},
				},
				"required": []string{"pattern"},
			},
		},
		{
			"name":        "ssh_grep",
			"description": "Search file contents with regex on the REMOTE server over SSH (uses rg or grep). Prefer this over built-in Grep.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern": map[string]any{"type": "string", "description": "Regular expression to search for"},
					"path":    map[string]any{"type": "string", "description": "File or directory on the remote server (defaults to project root)"},
					"glob":    map[string]any{"type": "string", "description": "Optional file glob filter, e.g. *.go"},
				},
				"required": []string{"pattern"},
			},
		},
	}
}

func (s *Server) callTool(ctx context.Context, t Target, name string, args map[string]any) (string, bool) {
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	mapPath := func(p string) string {
		if p == "" {
			return t.ProjectPath
		}
		if t.LocalPrefix != "" {
			if p == t.LocalPrefix {
				return t.ProjectPath
			}
			if strings.HasPrefix(p, t.LocalPrefix+"/") {
				return strings.TrimSuffix(t.ProjectPath, "/") + strings.TrimPrefix(p, t.LocalPrefix)
			}
		}
		if strings.HasPrefix(p, "/") {
			return p
		}
		return strings.TrimSuffix(t.ProjectPath, "/") + "/" + p
	}

	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

	switch name {
	case "ssh_glob":
		pat, _ := args["pattern"].(string)
		if pat == "" {
			return "pattern is required", true
		}
		base := t.ProjectPath
		if p, ok := args["path"].(string); ok && p != "" {
			base = mapPath(p)
		}
		script := fmt.Sprintf("find %s -path '*/.git' -prune -o -type f -print 2>/dev/null | head -n 50000", quote(base))
		out, _, code, err := sshexec.RunCommand(cctx, s.pool, t.ServerID, script, 40*time.Second)
		if err != nil {
			return "ssh_glob failed: " + err.Error(), true
		}
		if code != 0 && out == "" {
			return fmt.Sprintf("find failed with exit code %d", code), true
		}
		matcher := globToRegexp(pat)
		baseMatcher := globToRegexp(pat)
		matchBaseOnly := !strings.Contains(pat, "/")
		var matches []string
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			rel := strings.TrimPrefix(line, strings.TrimSuffix(base, "/")+"/")
			ok := false
			if matchBaseOnly {
				parts := strings.Split(rel, "/")
				ok = baseMatcher.MatchString(parts[len(parts)-1])
			} else {
				ok = matcher.MatchString(rel) || matcher.MatchString(line)
			}
			if ok {
				matches = append(matches, line)
				if len(matches) >= 200 {
					break
				}
			}
		}
		if len(matches) == 0 {
			return "No files matched pattern " + pat, false
		}
		return strings.Join(matches, "\n"), false

	case "ssh_grep":
		pat, _ := args["pattern"].(string)
		if pat == "" {
			return "pattern is required", true
		}
		target := t.ProjectPath
		if p, ok := args["path"].(string); ok && p != "" {
			target = mapPath(p)
		}
		globFlagRG := ""
		globFlagGrep := ""
		if g, ok := args["glob"].(string); ok && g != "" {
			globFlagRG = " -g " + quote(g)
			globFlagGrep = " --include=" + quote(g)
		}
		script := fmt.Sprintf(
			"if command -v rg >/dev/null 2>&1; then rg --line-number --no-heading --color=never --max-count 20%s -e %s -- %s; else grep -rnE%s -e %s -- %s; fi",
			globFlagRG, quote(pat), quote(target), globFlagGrep, quote(pat), quote(target),
		)
		out, errOut, code, err := sshexec.RunCommand(cctx, s.pool, t.ServerID, script, 35*time.Second)
		if err != nil {
			return "ssh_grep failed: " + err.Error(), true
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if code != 0 && strings.TrimSpace(out) == "" {
			if code == 1 || code == 2 {
				return "No matches found" + strings.TrimSpace(errOut), false
			}
			return strings.TrimSpace(errOut), false
		}
		if len(lines) > 200 {
			lines = lines[:200]
			out = strings.Join(lines, "\n") + "\n... (results truncated to 200 lines)"
		}
		if len(out) > 65536 {
			out = out[:65536] + "\n... (output truncated)"
		}
		return out, false
	}
	return "unknown tool " + name, true
}

func globToRegexp(pat string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	i := 0
	for i < len(pat) {
		c := pat[i]
		switch c {
		case '*':
			if i+1 < len(pat) && pat[i+1] == '*' {
				i += 2
				if i < len(pat) && pat[i] == '/' {
					b.WriteString("(?:.*/)?")
					i++
				} else {
					b.WriteString(".*")
				}
				continue
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
		i++
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile(regexp.QuoteMeta(pat))
	}
	return re
}
