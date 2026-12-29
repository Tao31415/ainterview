package transport

import (
	"context"
	"time"
)

// Checks share the connection's provider snapshot, but never enter the
// conversation queue, start a session or publish model output as chat/audio.
func (s *Server) handleProviderCheck(ctx context.Context, v *voicePipeline, env Envelope) {
	data, _ := env.Data.(map[string]any)
	kind, _ := data["kind"].(string)
	if kind != "llm" && kind != "asr" && kind != "tts" {
		_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Message: "unknown provider check"}})
		return
	}
	if _, running := v.checks.LoadOrStore(kind, true); running {
		return
	}
	go func() {
		checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		message := s.providers.Check(checkCtx, kind)
		v.checks.Delete(kind)
		_ = v.writeEnv(ctx, Envelope{Type: FrameProviderResult, Data: ProviderResult{Kind: kind, OK: message == "", Message: message}})
	}()
}
