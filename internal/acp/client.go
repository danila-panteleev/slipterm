package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("ACP error %d: %s", e.Code, e.Message)
}

type Handler interface {
	HandleAgentRequest(ctx context.Context, method string, params json.RawMessage) (any, *RPCError)
	HandleAgentNotification(method string, params json.RawMessage)
	OnDisconnect(gen int64)
}

type rpcIncoming struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type pendingCall struct {
	ch chan rpcIncoming
}

type Client struct {
	bin     string
	handler Handler

	mu      sync.Mutex
	cmd     *exec.Cmd
	running bool
	gen     int64
	stdin   io.WriteCloser
	pending map[int64]*pendingCall
	exited  chan struct{}

	writeMu sync.Mutex
	nextID  atomic.Int64

	notifCh chan rpcIncoming
}

func NewClient(bin string, handler Handler) *Client {
	c := &Client{
		bin:     bin,
		handler: handler,
		pending: make(map[int64]*pendingCall),
		notifCh: make(chan rpcIncoming, 4096),
	}
	go c.notifLoop()
	return c
}

func (c *Client) notifLoop() {
	for msg := range c.notifCh {
		if c.handler != nil {
			c.handler.HandleAgentNotification(msg.Method, msg.Params)
		}
	}
}

func (c *Client) Generation() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running {
		return 0
	}
	return c.gen
}

func (c *Client) EnsureStarted(ctx context.Context) (int64, error) {
	c.mu.Lock()
	if c.running {
		g := c.gen
		c.mu.Unlock()
		return g, nil
	}
	c.mu.Unlock()

	c.mu.Lock()
	if c.running {
		g := c.gen
		c.mu.Unlock()
		return g, nil
	}
	if c.bin == "" {
		c.mu.Unlock()
		return 0, errors.New("kimi binary not found (set SLIPTERM_KIMI_BIN or SLIPTERM_KIMI_BIN flag)")
	}

	cmd := exec.Command(c.bin, "acp")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.mu.Unlock()
		return 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.mu.Unlock()
		return 0, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		c.mu.Unlock()
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		c.mu.Unlock()
		return 0, fmt.Errorf("start kimi acp: %w", err)
	}
	c.gen++
	gen := c.gen
	exited := make(chan struct{})
	c.cmd = cmd
	c.stdin = stdin
	c.running = true
	c.exited = exited
	c.mu.Unlock()

	go drainStderr(stderr)
	go c.readLoop(stdout, gen)
	go func() {
		_ = cmd.Wait()
		c.handleExit(gen, exited)
	}()

	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var initRes json.RawMessage
	err = c.callRaw(initCtx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": true, "writeTextFile": true},
			"terminal": true,
		},
		"clientInfo": map[string]any{"name": "slipterm", "version": "0.1.0"},
	}, &initRes)
	if err != nil {
		log.Printf("acp initialize failed: %v", err)
		c.mu.Lock()
		if c.gen == gen && c.running {
			_ = c.cmd.Process.Kill()
		}
		c.mu.Unlock()
		return 0, err
	}
	return gen, nil
}

func drainStderr(r io.Reader) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		line = strings.TrimSpace(line)
		if line != "" {
			log.Printf("kimi acp stderr: %s", line)
		}
		if err != nil {
			return
		}
	}
}

func (c *Client) readLoop(stdout io.Reader, gen int64) {
	br := bufio.NewReaderSize(stdout, 256*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var msg rpcIncoming
			if uerr := json.Unmarshal(bytes.TrimSpace(line), &msg); uerr != nil {
				log.Printf("acp: unparseable line (%v): %.200s", uerr, string(line))
			} else {
				c.dispatch(msg)
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *Client) dispatch(msg rpcIncoming) {
	if msg.Method == "" {
		var id int64
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			return
		}
		c.mu.Lock()
		p, ok := c.pending[id]
		if ok {
			delete(c.pending, id)
		}
		c.mu.Unlock()
		if ok {
			select {
			case p.ch <- msg:
			default:
			}
		}
		return
	}

	if len(msg.ID) > 0 && string(msg.ID) != "null" {
		idRaw := append(json.RawMessage(nil), msg.ID...)
		method := msg.Method
		params := msg.Params
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			var resp map[string]any
			if c.handler == nil {
				resp = map[string]any{"jsonrpc": "2.0", "id": idRaw, "error": RPCError{Code: -32601, Message: "no handler"}}
			} else if res, rerr := c.handler.HandleAgentRequest(ctx, method, params); rerr != nil {
				resp = map[string]any{"jsonrpc": "2.0", "id": idRaw, "error": rerr}
			} else {
				if res == nil {
					res = map[string]any{}
				}
				resp = map[string]any{"jsonrpc": "2.0", "id": idRaw, "result": res}
			}
			if werr := c.writeJSON(resp); werr != nil {
				log.Printf("acp write response error: %v", werr)
			}
		}()
		return
	}

	c.notifCh <- msg
}

func (c *Client) handleExit(gen int64, exited chan struct{}) {
	c.mu.Lock()
	if c.gen != gen {
		c.mu.Unlock()
		return
	}
	c.running = false
	cmd := c.cmd
	c.cmd = nil
	c.stdin = nil
	pending := c.pending
	c.pending = make(map[int64]*pendingCall)
	c.mu.Unlock()

	close(exited)
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	for _, p := range pending {
		select {
		case p.ch <- rpcIncoming{Error: &RPCError{Code: -32001, Message: "kimi acp process exited"}}:
		default:
		}
	}
	if c.handler != nil {
		c.handler.OnDisconnect(gen)
	}
}

func (c *Client) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	stdin := c.stdin
	running := c.running
	c.mu.Unlock()
	if !running || stdin == nil {
		return errors.New("kimi acp process not running")
	}
	_, err = stdin.Write(data)
	return err
}

func (c *Client) callRaw(ctx context.Context, method string, params any, result any) error {
	id := c.nextID.Add(1)
	p := &pendingCall{ch: make(chan rpcIncoming, 1)}

	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return errors.New("kimi acp process not running")
	}
	c.pending[id] = p
	exited := c.exited
	c.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := c.writeJSON(msg); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case resp := <-p.ch:
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, result)
		}
		return nil
	case <-exited:
		return errors.New("kimi acp process exited")
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *Client) Call(ctx context.Context, method string, params any, result any) error {
	if _, err := c.EnsureStarted(ctx); err != nil {
		return err
	}
	return c.callRaw(ctx, method, params, result)
}

func (c *Client) Notify(method string, params any) error {
	if c.Generation() == 0 {
		return errors.New("kimi acp process not running")
	}
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}
	return c.writeJSON(msg)
}

func (c *Client) Stop() {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return
	}
	cmd := c.cmd
	c.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
