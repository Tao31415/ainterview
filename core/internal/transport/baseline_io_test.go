package transport

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Hold exactly one in-progress audio write, like a peer whose receive
// buffer has filled. Keep reads and cancellation running independently.
type pausedWriter struct {
	net.Conn
	arm, blocked, resume chan struct{}
}

func (w *pausedWriter) Write(b []byte) (int, error) {
	select {
	case <-w.arm:
		close(w.blocked)
		<-w.resume
	default:
	}
	return w.Conn.Write(b)
}

type pausedListener struct {
	net.Listener
	writer *pausedWriter
}

func (l pausedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.writer.Conn = c
	return l.writer, nil
}

// Cancellation, delivery of the barge-in frame, and audible silence are
// separate observations. This test covers the first two at the wire boundary.
func TestTransportBargeInDuringSlowIO(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		for _, stall := range []string{"notice-db", "reader"} {
			t.Run(wire+"/"+stall, func(t *testing.T) {
				testBargeInStall(t, wire, stall, nil)
			})
		}
	}
}

func testBargeInStall(t *testing.T, wire, stall string, install func(*Conversation, func())) {
	dir := t.TempDir()
	path := dir + "/test.db"
	store, err := storage.NewStore(path+"?_pragma=busy_timeout(3000)", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	w := &pausedWriter{arm: make(chan struct{}, 1), blocked: make(chan struct{}), resume: make(chan struct{})}
	releaseWrite := sync.OnceFunc(func() { close(w.resume) })
	speaking := make(chan context.Context, 2)
	start := make(chan struct{}, 1)
	tts := audioScript(func(ctx context.Context, _ string, chunk func([]byte) error) error {
		speaking <- ctx
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-start:
		}
		if err := chunk(pcmTone(1200, 24000)); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	conv := NewConversation(session.NewSession(0), store)
	s := NewServer(&model.Providers{LLM: fakeLLM{}, TTS: tts, ASR: fakeASR{"new input"}}, conv, interview.Constraint{}, nil, testVADConfig(), 24000)
	done := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		s.Handle(w, r)
	}))
	srv.Listener = pausedListener{srv.Listener, w}
	srv.Start()
	t.Cleanup(srv.Close)
	r := startReply(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws?reply_audio=1&audio="+wire)
	// httptest.Server.Close does not wait for upgraded connections.
	t.Cleanup(func() {
		releaseWrite()
		r.CloseNow()
		receive(t, done)
	})
	r.until(t, FrameLLMEnd)
	old := receive(t, speaking)
	resume := releaseWrite
	switch stall {
	case "append":
		install(conv, func() {
			close(w.blocked)
			<-w.resume
		})
	case "reader":
		w.arm <- struct{}{}
		start <- struct{}{}
		receive(t, w.blocked)
	case "notice-db":
		// Block the SQLite notice update after cancellation. This
		// is distinct from stalling PCM storage before onset.
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err = db.Exec("BEGIN IMMEDIATE"); err != nil {
			t.Fatal(err)
		}
		resume = sync.OnceFunc(func() {
			if _, err := db.Exec("ROLLBACK"); err != nil {
				t.Error(err)
			}
		})
		defer resume()
	}
	sent := time.Now()
	writeVoiceFrames(t, r.Conn, wire, 5, 5)
	// Hold a known boundary for 80 ms. The delay is an injected
	// condition, never a latency target for the product.
	const hold = 80 * time.Millisecond
	if stall == "append" {
		receive(t, w.blocked)
		select {
		case <-old.Done():
			t.Fatal("reply cancelled before the first recording write")
		case <-time.After(hold):
		}
		resume()
	}
	receive(t, old.Done())
	cancelDelay := time.Since(sent)
	var released chan struct{}
	if stall != "append" {
		released = make(chan struct{})
		timer := time.AfterFunc(hold, func() {
			close(released)
			resume()
		})
		defer timer.Stop()
	}
	if stall == "reader" {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		typ, _, err := r.Read(ctx)
		if err != nil || typ != websocket.MessageBinary {
			t.Fatalf("in-flight write: %v %v", typ, err)
		}
	}
	id := sessionIDOf(t, expectEvent(t, r.Conn, FrameBargeIn))
	if released != nil {
		select {
		case <-released:
		default:
			t.Fatal("notification arrived before the stalled operation resumed")
		}
	}
	t.Logf("cancel=%s, notification observed=%s", cancelDelay, time.Since(sent))
	accepted := expectEvent(t, r.Conn, FrameAsrResult)
	if id != r.SessionID || sessionIDOf(t, accepted) != id || accepted.Data.(map[string]any)["text"] != "new input" {
		t.Fatal("lost or misattributed input")
	}
	receive(t, speaking)
	messages, err := store.Messages(id)
	if err != nil || len(messages) != 4 || messages[2].Content != "new input" {
		t.Fatalf("committed %d messages: %v", len(messages), err)
	}
}
