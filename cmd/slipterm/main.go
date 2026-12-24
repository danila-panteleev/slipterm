package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"slipterm/internal/api"
	"slipterm/internal/config"
	"slipterm/internal/mcp"
	"slipterm/internal/session"
	"slipterm/internal/sshexec"
	"slipterm/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	st, err := store.Open(cfg.DBPath, cfg.SecretKey)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer st.Close()

	pool := sshexec.NewPool(func(serverID string) (sshexec.Credentials, error) {
		srv, err := st.GetServer(serverID)
		if err != nil {
			return sshexec.Credentials{}, err
		}
		return sshexec.Credentials{
			Host:               srv.Host,
			Port:               srv.Port,
			Username:           srv.Username,
			AuthType:           srv.AuthType,
			PrivateKey:         srv.PrivateKey,
			Passphrase:         srv.Passphrase,
			Password:           srv.Password,
			HostKeyFingerprint: srv.HostKeyFingerprint,
		}, nil
	}, func(serverID, fp string) {
		srv, err := st.GetServer(serverID)
		if err == nil && srv.HostKeyFingerprint == "" {
			_ = st.SetServerFingerprint(serverID, fp)
		}
	})

	mgr := session.NewManager(st, pool, cfg)
	defer mgr.Close()

	mcpSrv := mcp.New(pool, func(token string) (mcp.Target, bool) {
		serverID, projectPath, localPrefix, ok := mgr.ResolveToken(token)
		if !ok {
			return mcp.Target{}, false
		}
		return mcp.Target{ServerID: serverID, ProjectPath: projectPath, LocalPrefix: localPrefix}, true
	})

	apiSrv := api.New(st, pool, mgr, mcpSrv, cfg)

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		log.Fatalf("listen %s: %v", cfg.Addr, err)
	}
	// Always reach MCP via loopback so kimi acp on the same host can reach it
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err == nil {
		mgr.SetMCPBaseURL(fmt.Sprintf("http://127.0.0.1:%s", port))
	}

	httpSrv := &http.Server{
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shCtx)
	}()

	log.Printf("SlipTerm listening on http://%s (kimi: %s)", ln.Addr().String(), strings.TrimSpace(cfg.KimiBin))
	if cfg.Token != "" {
		_, p, _ := net.SplitHostPort(ln.Addr().String())
		log.Printf("Access token: %s (open http://<server-host>:%s/?token=%s)", cfg.Token, p, cfg.Token)
	}
	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("serve: %v", err)
	}
}
