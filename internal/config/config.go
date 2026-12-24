package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

type Config struct {
	Addr      string
	DataDir   string
	DBPath    string
	SecretKey []byte
	KimiBin   string
	WebDist   string
	Token     string
	AutoToken bool
}

func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	defaultData := filepath.Join(home, ".local", "share", "slipterm")
	if v := os.Getenv("SLIPTERM_DATA_DIR"); v != "" {
		defaultData = v
	}
	addr := flag.String("addr", envOr("SLIPTERM_ADDR", "127.0.0.1:8080"), "HTTP listen address")
	dataDir := flag.String("data-dir", defaultData, "Data directory")
	kimiBin := flag.String("kimi-bin", os.Getenv("SLIPTERM_KIMI_BIN"), "Path to kimi binary")
	webDist := flag.String("web-dist", envOr("SLIPTERM_WEB_DIST", ""), "Path to built frontend dist")
	token := flag.String("token", os.Getenv("SLIPTERM_TOKEN"), "Access token required for non-loopback bind")
	flag.Parse()

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	secret, err := loadOrCreateSecret(*dataDir)
	if err != nil {
		return nil, err
	}

	kb := *kimiBin
	if kb == "" {
		kb = detectKimi(home)
	}
	wd := *webDist
	if wd == "" {
		for _, cand := range []string{"web/dist", "../web/dist"} {
			if st, err := os.Stat(filepath.Join(cand, "index.html")); err == nil && !st.IsDir() {
				wd = cand
				break
			}
		}
	}

	tok := *token
	autoTok := false
	if tok == "" && !isLoopbackAddr(*addr) {
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		tok = hex.EncodeToString(raw)
		autoTok = true
	}

	return &Config{
		Addr:      *addr,
		DataDir:   *dataDir,
		DBPath:    filepath.Join(*dataDir, "slipterm.db"),
		SecretKey: secret,
		KimiBin:   kb,
		WebDist:   wd,
		Token:     tok,
		AutoToken: autoTok,
	}, nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func detectKimi(home string) string {
	candidates := []string{
		filepath.Join(home, ".kimi-code", "bin", "kimi"),
		filepath.Join(home, ".local", "bin", "kimi"),
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("kimi"); err == nil {
		return p
	}
	return ""
}

func loadOrCreateSecret(dir string) ([]byte, error) {
	p := filepath.Join(dir, "secret.key")
	data, err := os.ReadFile(p)
	if err == nil && len(data) >= 32 {
		return data[:32], nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}
