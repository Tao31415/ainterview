package transport

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
)

// Delay the return from Write after the client has received its snapshot.
// The page can already submit an HTTP edit while the handshake is in flight.
type snapshotListener struct {
	net.Listener
	sent, release chan struct{}
}

func (l *snapshotListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &snapshotConn{Conn: c, gate: l}, nil
}

type snapshotConn struct {
	net.Conn
	gate *snapshotListener
}

func (c *snapshotConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if bytes.Contains(p[:n], []byte(`"session.snapshot"`)) {
		close(c.gate.sent)
		<-c.gate.release
	}
	return n, err
}

func TestReviewChangeImmediatelyAfterSnapshot(t *testing.T) {
	conv := NewConversation(session.NewSession(0), newTestStore(t))
	server := NewServer(&model.Providers{}, conv, interview.Constraint{}, nil, testVADConfig(), 24000)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(server.Handle))
	gate := &snapshotListener{Listener: srv.Listener, sent: make(chan struct{}), release: make(chan struct{})}
	srv.Listener = gate
	srv.Start()
	defer srv.Close()
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	conn, _ := dialControl(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws")
	select {
	case <-gate.sent:
	case <-time.After(time.Second):
		t.Fatal("snapshot did not cross the write gate")
	}
	done := make(chan struct{})
	go func() {
		conv.ReviewChanged("edited")
		close(done)
	}()
	// A notification sent to no subscribers finishes immediately. A queued
	// write can only finish after the snapshot write is released.
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
	}
	release()
	<-done
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	if id := sessionIDOf(t, expectEvent(t, conn, "review.changed")); id != "edited" {
		t.Fatal("received a notification for a different session")
	}
	expectEvent(t, conn, FrameSessionStatus)
}
