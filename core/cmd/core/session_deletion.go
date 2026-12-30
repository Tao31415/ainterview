package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"

	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

func pendingCleanupsHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", 405)
			return
		}
		items, err := store.PendingCleanups()
		if err != nil {
			http.Error(w, "无法检查未完成的清理。", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(items)
	}
}

// The path and explicit confirmation must refer to exactly the same session.
// Never infer a scope, session ID or file name from the latest practice.
func deletionHandler(c *transport.Conversation, reads *sessionReads) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			http.Error(w, "method not allowed", 405)
			return
		}
		if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
			http.Error(w, "需要 JSON 确认。", 415)
			return
		}
		item, ok := readConfirmation(json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)))
		if !ok || item.SessionID != r.PathValue("id") {
			http.Error(w, "请核对会话和删除范围。", 400)
			return
		}
		pending, err := c.DeleteMaterials(item, reads.cancel)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, storage.ErrDeletionConflict):
			http.Error(w, "仅可删除已结束的会话，请先完成原范围的清理。", 409)
		case err != nil:
			http.Error(w, "无法保存删除操作，请检查本机存储后重试。", 500)
		default:
			w.Header().Set("Content-Type", "application/json")
			if pending {
				w.WriteHeader(http.StatusAccepted)
			}
			_ = json.NewEncoder(w).Encode(item)
		}
	}
}

// Reject ambiguous scope changes. Decoding directly into a struct would
// silently accept duplicate or case-insensitive keys and keep the last one.
func readConfirmation(dec *json.Decoder) (storage.Cleanup, bool) {
	var item storage.Cleanup
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return item, false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return item, false
		}
		switch key {
		case "session_id":
			if item.SessionID != "" || dec.Decode(&item.SessionID) != nil || item.SessionID == "" {
				return item, false
			}
		case "scope":
			if item.Scope != "" || dec.Decode(&item.Scope) != nil || (item.Scope != storage.DeleteAudio && item.Scope != storage.DeleteSession) {
				return item, false
			}
		default:
			return item, false
		}
	}
	end, err := dec.Token()
	return item, err == nil && end == json.Delim('}') && dec.Decode(new(any)) == io.EOF && item.SessionID != "" && item.Scope != ""
}

// Unlinking a PCM file doesn't revoke a reader's open descriptor or a ZIP
// that has already been assembled. Stop further writes from those requests.
// Never hold this mutex across HTTP writes or wait for a slow downloader.
type sessionReads struct {
	mu     sync.Mutex
	active map[*http.Request]context.CancelFunc
}

func (s *sessionReads) track(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		s.mu.Lock()
		s.active[r] = cancel
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.active, r)
			s.mu.Unlock()
		}()
		next(sessionWriter{w, ctx}, r.WithContext(ctx))
		if ctx.Err() != nil {
			// Do not let net/http finalize a revoked response as an empty 200.
			panic(http.ErrAbortHandler)
		}
	}
}

func (s *sessionReads) cancel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for r, cancel := range s.active {
		if r.PathValue("id") == id || r.PathValue("source") == id {
			cancel()
		}
	}
}

type sessionWriter struct {
	http.ResponseWriter
	ctx context.Context
}

func (w sessionWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(p)
}
