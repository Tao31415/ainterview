package transport

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/coder/websocket"
)

// Server handles WebSocket connections on the duplex channel.
type Server struct{}

// NewServer creates a transport server.
func NewServer() *Server {
	return &Server{}
}

// Handle upgrades an HTTP request to a WebSocket connection and serves the
// duplex channel until the client disconnects.
func (s *Server) Handle(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		log.Printf("transport: accept websocket: %v", err)
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	ctx := r.Context()
	log.Printf("transport: client connected")

	if err := writeEnvelope(ctx, conn, Envelope{Type: FrameHello}); err != nil {
		log.Printf("transport: send hello: %v", err)
		return
	}

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			log.Printf("transport: client disconnected: %v", err)
			return
		}
		if typ != websocket.MessageText {
			// Binary frames (audio) are reserved for a later slice; ignore for now.
			continue
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			_ = writeEnvelope(ctx, conn, Envelope{
				Type: FrameError,
				Data: ErrorPayload{Message: "invalid frame: " + err.Error()},
			})
			continue
		}
		s.handleFrame(ctx, conn, env)
	}
}

// handleFrame routes a single control/event frame.
func (s *Server) handleFrame(ctx context.Context, conn *websocket.Conn, env Envelope) {
	switch env.Type {
	case FrameSessionStart:
		_ = writeEnvelope(ctx, conn, Envelope{
			Type: FrameSessionStatus,
			Data: SessionStatus{Status: StatusActive},
		})
	case FrameSessionEnd:
		_ = writeEnvelope(ctx, conn, Envelope{Type: FrameSessionIdle})
	default:
		_ = writeEnvelope(ctx, conn, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "unknown frame type: " + string(env.Type)},
		})
	}
}

func writeEnvelope(ctx context.Context, conn *websocket.Conn, env Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}
