package transport

import (
	"context"
	"time"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

// The session owns finalization. A replacement connection may observe it,
// but cannot start another session or extend the original deadline.
type finalization struct {
	*Server
	deadline   time.Time
	timer      *time.Timer
	saveFailed bool
}

func (f *finalization) progress() *storage.Finalization {
	info := &storage.Finalization{Missing: f.store.EarlierGaps(), SaveFailed: f.saveFailed, DeadlineAt: f.deadline.UnixMilli(), Total: len(f.pending)}
	for i, in := range f.pending {
		if !in.ready {
			info.Pending++
		}
		if in.missing != "" {
			info.Missing = append(info.Missing, storage.MissingInput{Position: i + 1, Reason: in.missing})
		}
	}
	return info
}

func (s *Server) closingStatus() SessionStatus {
	id := s.store.SessionID()
	return SessionStatus{PlaybackMode: s.store.ActivePlaybackMode(), Opening: s.store.ActiveOpening(), Status: StatusFinalizing, SessionID: id, Finalization: s.closing.progress(), PracticeConfig: s.store.ActivePracticeConfig()}
}

func (s *Server) handleEnd(ctx context.Context, v *voicePipeline, env Envelope) {
	received := time.Now()
	s.transitions.Lock()
	defer s.transitions.Unlock()
	payload, _ := env.Data.(map[string]any)
	target, _ := payload["session_id"].(string)
	if target != "" && target != s.store.SessionID() {
		v.readOnlyError(ctx, "这场会话已经结束。")
		return
	}
	if s.closing != nil {
		if s.closing.saveFailed && target != "" {
			s.closing.advance()
			return
		}
		_ = v.writeEnv(ctx, Envelope{Type: FrameSessionStatus, Data: s.closingStatus()})
		return
	}
	if !v.canWrite() {
		v.readOnlyError(ctx, "当前页面不能结束会话。")
		return
	}
	v.dropCandidate()
	v.skipOpening(false)
	f := &finalization{Server: s, deadline: received.Add(s.FinalizationTimeout)}
	s.mu.Lock()
	s.closing = f
	s.releaseLocked(v.ownerID)
	if s.stopReply != nil {
		s.stopReply()
	}
	s.discardSpeech()
	s.mu.Unlock()
	v.sessionID = ""
	if v.partial != nil {
		v.transcribe(v.segmenter.Flush())
	}
	f.advance()
}

// Expiry discards only unresolved slots. Later inputs may have completed
// before the first one, including text queued behind a slow ASR request.
func (f *finalization) expire() {
	for _, in := range f.pending {
		if !in.ready {
			in.ready, in.missing = true, "timeout"
		}
	}
	f.advance()
}

// Call with transitions held. No new input can be reserved while closing.
func (f *finalization) advance() {
	f.saveFailed = false
	info := f.progress()
	tail := make([]storage.FinalInput, len(f.pending))
	for i, in := range f.pending {
		tail[i] = storage.FinalInput{Source: in.origin, Recording: in.recording, Ready: in.ready, Text: in.text, Missing: in.missing}
	}
	// Persist each completed slot before announcing progress. A fresh Core
	// can recover the resolved suffix without re-submitting provider calls.
	if err := f.store.SaveCheckpoint(info, tail); err != nil {
		f.saveFailed = true
	}
	for _, in := range f.pending {
		in.reportASRFailure()
	}
	if info.Pending > 0 {
		if f.timer == nil {
			f.timer = time.AfterFunc(time.Until(f.deadline), func() {
				f.transitions.Lock()
				defer f.transitions.Unlock()
				if f.closing == f && f.timer != nil {
					f.expire()
				}
			})
		}
		f.broadcast(context.Background(), FrameSessionStatus, f.closingStatus(), "")
		return
	}
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	f.mu.Lock()
	f.cancel()
	id := f.store.SessionID()
	practice := f.store.ActivePracticeConfig()
	opening := f.store.ActiveOpening()
	playback := f.store.ActivePlaybackMode()
	scorer := f.scorer
	if scorer != nil && practice != nil {
		scorer = scorer.WithRubric(practice.Rubric)
	}
	var msgs []storage.Message
	var state storage.ScoreState
	var err error
	var conditions *storage.ScoreConditions
	if !f.saveFailed {
		if scorer != nil {
			conditions = scorer.Conditions(f.providers)
		}
		msgs, state, err = f.store.CompleteFinalization(info, tail, conditions)
	}
	if f.saveFailed || err != nil {
		f.saveFailed = true
		f.mu.Unlock()
		f.broadcast(context.Background(), FrameSessionStatus, f.closingStatus(), "")
		return
	}
	f.reset()
	f.mu.Unlock()

	idle := SessionIdleData{
		SessionSnapshotData: SessionSnapshotData{PlaybackMode: playback, Opening: opening, Status: StatusIdle, SessionID: id, Finalization: info, Messages: snapshotMessages(msgs), PracticeConfig: practice},
		Scoring:             state.Status == storage.ScoreRunning,
		ScoreState:          state,
	}
	f.broadcast(context.Background(), FrameSessionIdle, idle, "")
	if idle.Scoring && scorer != nil {
		f.startScoring(id, msgs, state.Attempt, scorer, conditions.Scope)
	}
}

// Called once for the shared conversation, never again on provider reload.
func (s *Server) resumeFinalization() {
	cp := s.store.InterruptedFinalization()
	if cp == nil {
		return
	}
	s.transitions.Lock()
	defer s.transitions.Unlock()
	f := &finalization{Server: s, deadline: time.UnixMilli(cp.DeadlineAt)}
	s.closing = f
	for _, saved := range cp.Tail {
		if !saved.Ready {
			saved.Missing = "restart"
		}
		s.pending = append(s.pending, &input{origin: saved.Source, recording: saved.Recording, ready: true, text: saved.Text, missing: saved.Missing})
	}
	f.advance()
}
