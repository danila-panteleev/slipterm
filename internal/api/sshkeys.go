package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"
)

type UserSSHKeyInfo struct {
	Name       string `json:"name"`        // base key name, e.g. id_ed25519
	FileName   string `json:"file_name"`   // .pub filename or private filename
	PublicKey  string `json:"public_key"`  // OpenSSH authorized_keys format
	Fingerprint string `json:"fingerprint"` // SHA256:...
	HasPrivate bool   `json:"has_private"`
}

type UserSSHKeysResponse struct {
	Username string            `json:"username"`
	HomeDir  string            `json:"home_dir"`
	SSHDir   string            `json:"ssh_dir"`
	Keys     []UserSSHKeyInfo  `json:"keys"`
}

func listCurrentUserSSHKeys() (*UserSSHKeysResponse, error) {
	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	home := u.HomeDir
	sshDir := filepath.Join(home, ".ssh")
	res := &UserSSHKeysResponse{Username: u.Username, HomeDir: home, SSHDir: sshDir, Keys: []UserSSHKeyInfo{}}

	entries, err := os.ReadDir(sshDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, nil
	}

	seen := map[string]bool{}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".pub") {
			base := strings.TrimSuffix(name, ".pub")
			if !seen[base] {
				seen[base] = true
				names = append(names, base)
			}
		}
	}
	sort.Slice(names, func(i, j int) bool {
		prio := func(n string) int {
			switch n {
			case "id_ed25519":
				return 0
			case "id_rsa":
				return 1
			case "id_ecdsa":
				return 2
			}
			return 3
		}
		pi, pj := prio(names[i]), prio(names[j])
		if pi != pj {
			return pi < pj
		}
		return names[i] < names[j]
	})

	for _, base := range names {
		privPath := filepath.Join(sshDir, base)
		pubPath := privPath + ".pub"
		hasPriv := fileExists(privPath)

		pubRaw, err := os.ReadFile(pubPath)
		var pubKeyStr string
		if err == nil {
			if parsed, _, _, _, perr := ssh.ParseAuthorizedKey(pubRaw); perr == nil {
				pubKeyStr = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed)))
			}
		}
		if pubKeyStr == "" && hasPriv {
			if pk, derr := derivePublicKey(privPath); derr == nil {
				pubKeyStr = pk
			}
		}
		if pubKeyStr == "" {
			continue
		}
		fp := ""
		if pk, _, _, _, perr := ssh.ParseAuthorizedKey([]byte(pubKeyStr)); perr == nil {
			fp = ssh.FingerprintSHA256(pk)
		}
		res.Keys = append(res.Keys, UserSSHKeyInfo{
			Name:        base,
			FileName:    filepath.Base(pubPath),
			PublicKey:   pubKeyStr,
			Fingerprint: fp,
			HasPrivate:  hasPriv,
		})
	}
	return res, nil
}

func derivePublicKey(privPath string) (string, error) {
	data, err := os.ReadFile(privPath)
	if err != nil {
		return "", err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func (s *Server) userSSHKeys(w http.ResponseWriter, r *http.Request) {
	res, err := listCurrentUserSSHKeys()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) useUserKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := listCurrentUserSSHKeys()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Only allow exact key names discovered in current user's ~/.ssh (no arbitrary paths)
	allowed := false
	for _, k := range res.Keys {
		if k.Name == body.Name && k.HasPrivate {
			allowed = true
			break
		}
	}
	if !allowed {
		writeErr(w, http.StatusBadRequest, errors.New("unknown or non-private user key"))
		return
	}
	privPath := filepath.Join(res.SSHDir, body.Name)
	data, err := os.ReadFile(privPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"private_key": string(data)})
}
