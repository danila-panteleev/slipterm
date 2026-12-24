package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

type Store struct {
	rdb *sql.DB
	wdb *sql.DB
	key []byte
}

func Open(dbPath string, key []byte) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(1)")
	dsn := "file:" + dbPath + "?" + q.Encode()

	wdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	wdb.SetMaxOpenConns(1)
	rdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		wdb.Close()
		return nil, err
	}
	rdb.SetMaxOpenConns(16)

	s := &Store{rdb: rdb, wdb: wdb, key: key}
	if err := s.migrate(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	rerr := s.rdb.Close()
	werr := s.wdb.Close()
	if werr != nil {
		return werr
	}
	return rerr
}

func (s *Store) migrate() error {
	_, err := s.wdb.Exec(`
CREATE TABLE IF NOT EXISTS servers (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    host TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL,
    auth_type TEXT NOT NULL,
    private_key_enc TEXT NOT NULL DEFAULT '',
    passphrase_enc TEXT NOT NULL DEFAULT '',
    password_enc TEXT NOT NULL DEFAULT '',
    host_key_fingerprint TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS projects (
    id TEXT PRIMARY KEY,
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    remote_path TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE(server_id, remote_path)
);
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    kimi_session_id TEXT NOT NULL DEFAULT '',
    mode TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    harness TEXT NOT NULL DEFAULT 'kimi-code',
    options_json TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_projects_server ON projects(server_id);
CREATE INDEX IF NOT EXISTS idx_sessions_project ON sessions(project_id, updated_at DESC);
CREATE TABLE IF NOT EXISTS events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    kind TEXT NOT NULL,
    payload TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(session_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_events_session ON events(session_id, seq);
`)
	if err != nil {
		return err
	}
	return s.migrateColumns()
}

func (s *Store) migrateColumns() error {
	rows, err := s.wdb.Query(`PRAGMA table_info(sessions)`)
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	rows.Close()

	if !cols["harness"] {
		if _, err := s.wdb.Exec(`ALTER TABLE sessions ADD COLUMN harness TEXT NOT NULL DEFAULT 'kimi-code'`); err != nil {
			return err
		}
	}
	if !cols["options_json"] {
		if _, err := s.wdb.Exec(`ALTER TABLE sessions ADD COLUMN options_json TEXT NOT NULL DEFAULT '{}'`); err != nil {
			return err
		}
	}
	return nil
}

func scanServer(row interface{ Scan(...any) error }, decrypt func(string) (string, error)) (*Server, error) {
	var srv Server
	var pkEnc, ppEnc, pwEnc string
	var createdMS int64
	err := row.Scan(&srv.ID, &srv.Name, &srv.Host, &srv.Port, &srv.Username, &srv.AuthType, &pkEnc, &ppEnc, &pwEnc, &srv.HostKeyFingerprint, &createdMS)
	if err != nil {
		return nil, err
	}
	srv.CreatedAt = time.UnixMilli(createdMS)
	srv.PrivateKey, err = decrypt(pkEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt private key: %w", err)
	}
	srv.Passphrase, err = decrypt(ppEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt passphrase: %w", err)
	}
	srv.Password, err = decrypt(pwEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt password: %w", err)
	}
	return &srv, nil
}

const serverCols = `id, name, host, port, username, auth_type, private_key_enc, passphrase_enc, password_enc, host_key_fingerprint, created_at`

func (s *Store) ListServers() ([]*Server, error) {
	rows, err := s.rdb.Query(`SELECT ` + serverCols + ` FROM servers ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Server{}
	dec := func(v string) (string, error) { return decryptSecret(s.key, v) }
	for rows.Next() {
		srv, err := scanServer(rows, dec)
		if err != nil {
			return nil, err
		}
		out = append(out, srv)
	}
	return out, rows.Err()
}

func (s *Store) GetServer(id string) (*Server, error) {
	row := s.rdb.QueryRow(`SELECT `+serverCols+` FROM servers WHERE id = ?`, id)
	dec := func(v string) (string, error) { return decryptSecret(s.key, v) }
	srv, err := scanServer(row, dec)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return srv, err
}

func (s *Store) CreateServer(in *ServerInput) (*Server, error) {
	in.Validate()
	pk, err := encryptSecret(s.key, []byte(in.PrivateKey))
	if err != nil {
		return nil, err
	}
	pp, err := encryptSecret(s.key, []byte(in.Passphrase))
	if err != nil {
		return nil, err
	}
	pw, err := encryptSecret(s.key, []byte(in.Password))
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	now := time.Now().UnixMilli()
	_, err = s.wdb.Exec(`INSERT INTO servers (id, name, host, port, username, auth_type, private_key_enc, passphrase_enc, password_enc, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		id, in.Name, in.Host, in.Port, in.Username, in.AuthType, pk, pp, pw, now)
	if err != nil {
		return nil, err
	}
	return s.GetServer(id)
}

func (s *Store) UpdateServer(id string, in *ServerInput) (*Server, error) {
	cur, err := s.GetServer(id)
	if err != nil {
		return nil, err
	}
	in.Validate()
	cur.Name = in.Name
	cur.Host = in.Host
	cur.Port = in.Port
	cur.Username = in.Username
	cur.AuthType = in.AuthType
	cur.PrivateKey = in.PrivateKey
	cur.Passphrase = in.Passphrase
	cur.Password = in.Password
	cur.HostKeyFingerprint = "" // reset TOFU if connection details change
	pk, _ := encryptSecret(s.key, []byte(cur.PrivateKey))
	pp, _ := encryptSecret(s.key, []byte(cur.Passphrase))
	pw, _ := encryptSecret(s.key, []byte(cur.Password))
	res, err := s.wdb.Exec(`UPDATE servers SET name=?, host=?, port=?, username=?, auth_type=?, private_key_enc=?, passphrase_enc=?, password_enc=?, host_key_fingerprint='' WHERE id=?`,
		cur.Name, cur.Host, cur.Port, cur.Username, cur.AuthType, pk, pp, pw, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetServer(id)
}

func (s *Store) SetServerFingerprint(id, fp string) error {
	_, err := s.wdb.Exec(`UPDATE servers SET host_key_fingerprint = ? WHERE id = ?`, fp, id)
	return err
}

func (s *Store) DeleteServer(id string) error {
	res, err := s.wdb.Exec(`DELETE FROM servers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateProject(serverID, name, remotePath string) (*Project, error) {
	p := &Project{ID: uuid.NewString(), ServerID: serverID, Name: name, RemotePath: remotePath, CreatedAt: time.Now()}
	if p.Name == "" {
		p.Name = remotePath
	}
	_, err := s.wdb.Exec(`INSERT INTO projects (id, server_id, name, remote_path, created_at) VALUES (?,?,?,?,?)`,
		p.ID, p.ServerID, p.Name, p.RemotePath, p.CreatedAt.UnixMilli())
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Store) ListProjects(serverID string) ([]*Project, error) {
	q := `SELECT id, server_id, name, remote_path, created_at FROM projects`
	args := []any{}
	if serverID != "" {
		q += ` WHERE server_id = ?`
		args = append(args, serverID)
	}
	q += ` ORDER BY created_at ASC`
	rows, err := s.rdb.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Project{}
	for rows.Next() {
		var p Project
		var ms int64
		if err := rows.Scan(&p.ID, &p.ServerID, &p.Name, &p.RemotePath, &ms); err != nil {
			return nil, err
		}
		p.CreatedAt = time.UnixMilli(ms)
		out = append(out, &p)
	}
	return out, rows.Err()
}

func (s *Store) GetProject(id string) (*Project, error) {
	var p Project
	var ms int64
	err := s.rdb.QueryRow(`SELECT id, server_id, name, remote_path, created_at FROM projects WHERE id = ?`, id).
		Scan(&p.ID, &p.ServerID, &p.Name, &p.RemotePath, &ms)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.CreatedAt = time.UnixMilli(ms)
	return &p, nil
}

func (s *Store) DeleteProject(id string) error {
	res, err := s.wdb.Exec(`DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateSession(projectID, title string, harnessID ...string) (*Session, error) {
	now := time.Now()
	h := "kimi-code"
	if len(harnessID) > 0 && harnessID[0] != "" {
		h = harnessID[0]
	}
	sess := &Session{ID: uuid.NewString(), ProjectID: projectID, Title: title, Harness: h, Options: map[string]string{}, CreatedAt: now, UpdatedAt: now}
	if sess.Title == "" {
		sess.Title = "Новая сессия"
	}
	_, err := s.wdb.Exec(`INSERT INTO sessions (id, project_id, title, harness, options_json, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
		sess.ID, sess.ProjectID, sess.Title, sess.Harness, "{}", now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	return sess, nil
}

func scanSession(row interface{ Scan(...any) error }) (*Session, error) {
	var sess Session
	var c, u int64
	var optsJSON string
	err := row.Scan(&sess.ID, &sess.ProjectID, &sess.Title, &sess.KimiSessionID, &sess.Mode, &sess.Model, &sess.Harness, &optsJSON, &c, &u)
	if err != nil {
		return nil, err
	}
	if sess.Harness == "" {
		sess.Harness = "kimi-code"
	}
	sess.Options = map[string]string{}
	if optsJSON != "" {
		_ = json.Unmarshal([]byte(optsJSON), &sess.Options)
	}
	sess.CreatedAt = time.UnixMilli(c)
	sess.UpdatedAt = time.UnixMilli(u)
	return &sess, nil
}

const sessionCols = `id, project_id, title, kimi_session_id, mode, model, harness, options_json, created_at, updated_at`

func (s *Store) GetSession(id string) (*Session, error) {
	sess, err := scanSession(s.rdb.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sess, err
}

func (s *Store) ListSessions(projectID string) ([]*Session, error) {
	q := `SELECT ` + sessionCols + ` FROM sessions`
	args := []any{}
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY updated_at DESC`
	rows, err := s.rdb.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Session{}
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSessionMeta(id string, title, mode, model *string) error {
	cur, err := s.GetSession(id)
	if err != nil {
		return err
	}
	if title != nil {
		cur.Title = *title
	}
	if mode != nil {
		cur.Mode = *mode
	}
	if model != nil {
		cur.Model = *model
	}
	_, err = s.wdb.Exec(`UPDATE sessions SET title=?, mode=?, model=?, updated_at=? WHERE id=?`,
		cur.Title, cur.Mode, cur.Model, time.Now().UnixMilli(), id)
	return err
}

func (s *Store) SaveSessionOptions(id string, opts map[string]string) error {
	if opts == nil {
		opts = map[string]string{}
	}
	raw, err := json.Marshal(opts)
	if err != nil {
		return err
	}
	_, err = s.wdb.Exec(`UPDATE sessions SET options_json=?, updated_at=? WHERE id=?`, string(raw), time.Now().UnixMilli(), id)
	return err
}

func (s *Store) UpdateSessionKimiID(id, kimiSessionID string) error {
	_, err := s.wdb.Exec(`UPDATE sessions SET kimi_session_id=?, updated_at=? WHERE id=?`, kimiSessionID, time.Now().UnixMilli(), id)
	return err
}

func (s *Store) TouchSession(id string) error {
	_, err := s.wdb.Exec(`UPDATE sessions SET updated_at=? WHERE id=?`, time.Now().UnixMilli(), id)
	return err
}

func (s *Store) DeleteSession(id string) error {
	res, err := s.wdb.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpsertEvent(sessionID string, seq int64, kind string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = s.wdb.Exec(`INSERT INTO events (session_id, seq, kind, payload, updated_at) VALUES (?,?,?,?,?)
		ON CONFLICT(session_id, seq) DO UPDATE SET kind=excluded.kind, payload=excluded.payload, updated_at=excluded.updated_at`,
		sessionID, seq, kind, string(raw), time.Now().UnixMilli())
	return err
}

func (s *Store) ListEvents(sessionID string) ([]*Event, error) {
	rows, err := s.rdb.Query(`SELECT id, session_id, seq, kind, payload, updated_at FROM events WHERE session_id = ? ORDER BY seq ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Event{}
	for rows.Next() {
		var e Event
		var payload string
		var ms int64
		if err := rows.Scan(&e.ID, &e.SessionID, &e.Seq, &e.Kind, &payload, &ms); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		e.UpdatedAt = time.UnixMilli(ms)
		out = append(out, &e)
	}
	return out, rows.Err()
}

func (s *Store) NextSeq(sessionID string) (int64, error) {
	var seq int64
	err := s.rdb.QueryRow(`SELECT COALESCE(MAX(seq), 0) + 1 FROM events WHERE session_id = ?`, sessionID).Scan(&seq)
	return seq, err
}

var ErrNotFound = errors.New("not found")
