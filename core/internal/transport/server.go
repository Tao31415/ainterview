package transport

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/audio"
)

// Server handles WebSocket connections on the duplex channel.
type Server struct {
	audio *audio.Pipeline
}

// NewServer creates a transport server.
func NewServer() *Server {
	return &Server{audio: audio.NewPipeline()}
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
		if typ == websocket.MessageBinary {
			// Audio frames: route through the audio pipeline and send back
			// the downlink audio.
			downlink := s.audio.Process(ctx, data)
			if len(downlink) > 0 {
				if err := conn.Write(ctx, websocket.MessageBinary, downlink); err != nil {
					log.Printf("transport: write downlink audio: %v", err)
					return
				}
			}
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
