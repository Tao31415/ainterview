package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

func seedV1(t *testing.T, root string) {
	t.Helper()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(filepath.Join(data, "audio"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(data, "ainterview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
	CREATE TABLE sessions(id TEXT PRIMARY KEY,started_at INTEGER,ended_at INTEGER);
	CREATE TABLE messages(id INTEGER PRIMARY KEY AUTOINCREMENT,session_id TEXT,role TEXT,content TEXT,created_at INTEGER);
	CREATE TABLE scores(id INTEGER PRIMARY KEY AUTOINCREMENT,session_id TEXT,overall REAL,created_at INTEGER);
	CREATE TABLE dimension_scores(id INTEGER PRIMARY KEY AUTOINCREMENT,session_id TEXT,name TEXT,score REAL);
	INSERT INTO sessions VALUES ('old',1,2);
	INSERT INTO messages VALUES(1,'old','assistant','项目背景？',1),(2,'old','user','离线练习',2);
	INSERT INTO scores VALUES(8,'old',72,3);
	INSERT INTO dimension_scores VALUES(11,'old','legacy',73);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("interview:\n  persona: 旧面试官\n  rubric: [{name: legacy}]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "audio", "old.pcm"), []byte{1, 2, 3, 4}, 0600); err != nil {
		t.Fatal(err)
	}
}

func profileBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDesktopUpgradeV1(t *testing.T) {
	root := t.TempDir()
	seedV1(t, root)
	original := filepath.Join(root, "data", "ainterview.db")
	before := profileBytes(t, original)
	for range 3 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		stop, err := launchDesktop(t.Context(), addr, root, fstest.MapFS{})
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer stop()
			base := "http://" + addr
			if !bytes.Contains(request(t, "GET", base+"/practice-configs", nil, 200), []byte("旧面试官")) {
				t.Fatal("legacy config lost")
			}
			var history []sessionSummaryResponse
			if err := json.Unmarshal(request(t, "GET", base+"/sessions", nil, 200), &history); err != nil || len(history) != 1 || history[0].SessionID != "old" {
				t.Fatal("history changed")
			}
			raw := request(t, "GET", base+"/sessions/old", nil, 200)
			report := reportList(t, raw, "old", 1)[0]
			if report.Overall != 72 || report.Model != nil || report.Dimensions[0].Score != 73 || report.Dimensions[0].Weight != nil || !bytes.Contains(raw, []byte("离线练习")) {
				t.Fatal("lost or invented evidence")
			}
			request(t, "GET", base+"/sessions/old/messages/2/audio", nil, 404)
			archive := readExport(t, base+"/sessions/old/export")
			if !bytes.Contains(archive["index.html"], []byte("未知")) || len(archive) != 2 {
				t.Fatal("guessed recording range")
			}
		}()
		if !bytes.Equal(before, profileBytes(t, original)) {
			t.Fatal("modified v1")
		}
		if !bytes.Equal(profileBytes(t, filepath.Join(root, "current", "audio", "old.pcm")), []byte{1, 2, 3, 4}) {
			t.Fatal("lost unlocated audio")
		}
	}
}

func TestDesktopUpgradeRetry(t *testing.T) {
	root := t.TempDir()
	seedV1(t, root)
	old := filepath.Join(root, "data", "ainterview.db")
	before := profileBytes(t, old)
	current := filepath.Join(root, "current")
	// Leave a complete but unpublished directory as a killed launcher would.
	stale := filepath.Join(root, ".upgrade-interrupted")
	if err := os.Mkdir(stale, 0700); err != nil {
		t.Fatal(err)
	}
	if err := stageProfile(t.Context(), root, stale); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "config.yaml"), []byte("llm: [invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := desktopProfile(ctx, root); !errors.Is(err, errUpgrade) {
		t.Fatalf("canceled: %v", err)
	}
	pcm := filepath.Join(root, "data", "audio", "old.pcm")
	if err := os.Rename(pcm, pcm+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pcm+".saved", pcm); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopProfile(t.Context(), root); err == nil || !strings.Contains(err.Error(), "原资料已保留") {
		t.Fatal("link accepted")
	}
	if _, err := os.Stat(current); !errors.Is(err, os.ErrNotExist) || !bytes.Equal(before, profileBytes(t, old)) {
		t.Fatal("published partial or changed v1")
	}
	if err := os.Rename(pcm+".saved", pcm); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopProfile(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(current, current+".saved"); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopProfile(t.Context(), root); !errors.Is(err, errProfile) {
		t.Fatal("restored stale legacy data")
	}
}

func TestDesktopUpgradeNoResurrection(t *testing.T) {
	root := t.TempDir()
	audio := filepath.Join(root, "audio")
	s, err := storage.NewStore(filepath.Join(root, "ainterview.db"), audio)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{storage.DeleteSession, storage.DeleteAudio, ""} {
		id, err := s.StartSession()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AppendAudio([]byte{1, 2}); err != nil {
			t.Fatal(err)
		}
		if scope == "" {
			break
		}
		if err := s.EndSession(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Delete(storage.Cleanup{SessionID: id, Scope: scope}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.AudioPath(id), []byte("orphan"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	active := s.SessionID()
	if err := s.SaveMessage("user", "继续"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	current, err := desktopProfile(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(current, "audio")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != active+".pcm" {
		t.Fatal("restored deleted recording")
	}
	restored, err := storage.NewStore(filepath.Join(current, "ainterview.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	msgs, err := restored.Messages(active)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "继续" || restored.SessionID() != active {
		t.Fatal("lost active session")
	}
	if start, err := restored.AppendAudio([]byte{3, 4}); err != nil || start != 1 {
		t.Fatal("did not resume original audio")
	}
	if len(profileBytes(t, filepath.Join(audio, active+".pcm"))) != 2 {
		t.Fatal("backup shares writes")
	}
}

func TestDesktopUpgradePreservesWALAndRejectsBadCopies(t *testing.T) {
	t.Run("uncheckpointed WAL", func(t *testing.T) {
		root := t.TempDir()
		seedV1(t, root)
		path := filepath.Join(root, "data", "ainterview.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec("PRAGMA journal_mode=WAL; UPDATE scores SET overall=90"); err != nil {
			t.Fatal(err)
		}
		wal := profileBytes(t, path+"-wal")
		current, err := desktopProfile(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		store, err := storage.NewStore(filepath.Join(current, "ainterview.db"), filepath.Join(current, "audio"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		score, err := store.LatestScore()
		if err != nil || score.Overall != 90 || !bytes.Equal(wal, profileBytes(t, path+"-wal")) {
			t.Fatal("WAL lost or checkpointed in source")
		}
	})
	for _, cause := range []string{"ambiguous", "empty", "missing", "invalid reference", "unrelated"} {
		t.Run(cause, func(t *testing.T) {
			root := t.TempDir()
			seedV1(t, root)
			path := filepath.Join(root, "data", "ainterview.db")
			switch cause {
			case "ambiguous":
				if err := os.WriteFile(filepath.Join(root, "ainterview.db"), []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			case "empty":
				if err := os.Truncate(path, 0); err != nil {
					t.Fatal(err)
				}
			case "missing":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "invalid reference", "unrelated":
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				query := "UPDATE dimension_scores SET session_id='absent'"
				if cause == "unrelated" {
					query = "DROP TABLE messages"
				}
				_, err = db.Exec(query)
				db.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := desktopProfile(t.Context(), root); !errors.Is(err, errUpgrade) {
				t.Fatal("bad copy accepted")
			}
			if _, err := os.Stat(filepath.Join(root, "current")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("bad copy published")
			}
		})
	}
}
