package store

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestStoreCRUDEncryptionAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	key := bytes.Repeat([]byte("k"), 32)

	s, err := Open(dbPath, key)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	secretPw := "super-secret-pw-98765"
	srv, err := s.CreateServer(&ServerInput{
		Name: "web-1", Host: "127.0.0.1", Port: 22, Username: "root", AuthType: "password", Password: secretPw,
	})
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	got, err := s.GetServer(srv.ID)
	if err != nil || got.Password != secretPw {
		t.Fatalf("expected decrypted password, got %+v err=%v", got, err)
	}
	rawDB, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawDB, []byte(secretPw)) {
		t.Fatal("plaintext password found unencrypted in sqlite file")
	}

	proj, err := s.CreateProject(srv.ID, "app", "/srv/app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(srv.ID, "app2", "/srv/app"); err == nil {
		t.Fatal("expected unique constraint on server_id+remote_path")
	}

	const N = 40
	sessions := make([]*Session, N)
	for i := 0; i < N; i++ {
		sessions[i], err = s.CreateSession(proj.ID, fmt.Sprintf("s-%d", i))
		if err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	errs := make(chan error, N*40)
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				if err := s.UpsertEvent(sessions[idx].ID, int64(j+1), "assistant", map[string]string{"text": fmt.Sprintf("chunk %d", j)}); err != nil {
					errs <- err
					return
				}
				if _, err := s.ListEvents(sessions[idx].ID); err != nil {
					errs <- err
					return
				}
				_ = s.TouchSession(sessions[idx].ID)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent store error: %v", e)
	}

	for i := 0; i < N; i++ {
		evs, err := s.ListEvents(sessions[i].ID)
		if err != nil || len(evs) != 40 {
			t.Fatalf("expected 40 events, got %d err=%v", len(evs), err)
		}
	}

	if err := s.DeleteServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetProject(proj.ID); err != ErrNotFound {
		t.Fatalf("expected cascade delete of project, got %v", err)
	}
}

func TestMigrateLegacySessionsTable(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")
	// Create DB with pre-harness schema via raw sqlite
	raw, err := openRawSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, project_id TEXT NOT NULL, title TEXT NOT NULL, kimi_session_id TEXT NOT NULL DEFAULT '', mode TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	s, err := Open(dbPath, []byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatalf("open migrated db: %v", err)
	}
	defer s.Close()

	sess, err := s.CreateSession("p1", "legacy test")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Harness != "kimi-code" {
		t.Fatalf("expected default harness kimi-code, got %q", got.Harness)
	}
	opts := map[string]string{"model": "m2", "thinking": "max"}
	if err := s.SaveSessionOptions(sess.ID, opts); err != nil {
		t.Fatal(err)
	}
	got2, _ := s.GetSession(sess.ID)
	if got2.Options["model"] != "m2" || got2.Options["thinking"] != "max" {
		t.Fatalf("options not persisted: %+v", got2.Options)
	}
}
