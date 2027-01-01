package transport

import "github.com/Tao31415/ainterview/core/internal/storage"

// FrameType identifies the kind of a text frame carried over the duplex channel.
type FrameType string

// Control commands sent from the UI to the Core.
const (
	FrameCaptureStop     FrameType = "audio.capture.stop"
	FrameAudioProgress   FrameType = "audio.progress"
	FrameAudioPlayback   FrameType = "audio.playback"
	FrameAudioResume     FrameType = "audio.resume"
	FrameProviderCheck   FrameType = "provider.check"
	FrameSessionStart    FrameType = "session.start"
	FrameSessionRetake   FrameType = "session.retake"
	FrameOpeningPlayback FrameType = "opening.playback"
	FrameSessionEnd      FrameType = "session.end"
	FrameChatSend        FrameType = "chat.send"
	FrameScoreRetry      FrameType = "score.retry"
	FrameScoreRerun      FrameType = "score.rerun"
)

// Events sent from the Core to the UI.
const (
	FrameDuck            FrameType = "audio.duck"
	FrameSegmentEnd      FrameType = "audio.segment.end"
	FrameReplyEnd        FrameType = "audio.reply.end"
	FrameReplyStatus     FrameType = "audio.reply.status"
	FrameProviderResult  FrameType = "provider.result"
	FrameOpeningAudioEnd FrameType = "opening.audio.end"
	FrameHello           FrameType = "hello"
	FrameSessionStatus   FrameType = "session.status"
	FrameSessionIdle     FrameType = "session.idle"
	FrameLLMDelta        FrameType = "llm.delta"
	FrameLLMEnd          FrameType = "llm.done"
	FrameChatAccepted    FrameType = "chat.accepted"
	FrameAsrResult       FrameType = "asr.result"
	FrameScoreStatus     FrameType = "score.status"
	FrameScoreResult     FrameType = "score.result"
	FrameSessionSnapshot FrameType = "session.snapshot"
	FrameBargeIn         FrameType = "barge-in"
	FrameError           FrameType = "error"
)

// Envelope is the JSON-serializable text frame exchanged over the channel.
// Audio samples travel in separate binary frames.
type Envelope struct {
	Type FrameType `json:"type"`
	Data any       `json:"data,omitempty"`
}

// SessionRef identifies the originating session for events without text.
type SessionRef struct {
	SessionID string `json:"session_id"`
}

// SessionStatus is the payload of a session.status or session.idle event.
// Control tells the receiving page whether it owns the active session.
type SessionStatus struct {
	Retake         *storage.RetakeSource   `json:"retake,omitempty"`
	PlaybackMode   string                  `json:"playback_mode,omitempty"`
	Opening        *storage.Opening        `json:"opening,omitempty"`
	Finalization   *storage.Finalization   `json:"finalization,omitempty"`
	PracticeConfig *storage.PracticeConfig `json:"practice_config,omitempty"`
	Status         string                  `json:"status"`
	SessionID      string                  `json:"session_id"`
	Control        bool                    `json:"control"`
}

// ErrorPayload is the payload of an error event.
type ErrorPayload struct {
	ReplyID   uint32 `json:"reply_id,omitempty"`
	Kind      string `json:"kind,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Message   string `json:"message"`
}

// ChatSendData is the payload of a chat.send control frame.
type ChatSendData struct {
	TextOnly bool   `json:"text_only,omitempty"`
	Text     string `json:"text"`
}

// TurnTextData carries a persisted user input or a streamed assistant delta.
type TurnTextData struct {
	ReplyID   uint32 `json:"reply_id,omitempty"`
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}

// ScoreDimensionData is one rubric dimension in a score.result event.
type ScoreDimensionData struct {
	Name  string  `json:"name"`
	Score float64 `json:"score"`
}

// ScoreResultData is the payload of a score.result event (a completed scoring
// run for a session).
type ScoreResultData struct {
	SessionID  string               `json:"session_id"`
	Overall    float64              `json:"overall"`
	Dimensions []ScoreDimensionData `json:"dimensions"`
	CreatedAt  int64                `json:"created_at"`
}

// SnapshotMessage is one persisted turn in a session.snapshot event.
type SnapshotMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// SessionSnapshotData is the payload of session.snapshot sent on connect so a
// reconnecting UI can restore session state from persisted storage. Control is
// true only when this connection is the single controller of an active session.
type SessionSnapshotData struct {
	Retake         *storage.RetakeSource   `json:"retake,omitempty"`
	Reply          *ReplyState             `json:"reply,omitempty"`
	PlaybackMode   string                  `json:"playback_mode,omitempty"`
	Opening        *storage.Opening        `json:"opening,omitempty"`
	Finalization   *storage.Finalization   `json:"finalization,omitempty"`
	PracticeConfig *storage.PracticeConfig `json:"practice_config,omitempty"`
	Status         string                  `json:"status"`
	SessionID      string                  `json:"session_id"`
	Control        bool                    `json:"control"`
	Messages       []SnapshotMessage       `json:"messages"`
}

// SessionIdleData replaces any partial local turns with the committed transcript.
type SessionIdleData struct {
	storage.ScoreState
	SessionSnapshotData
	Scoring bool `json:"scoring"`
}

// Session status values.
const (
	StatusFinalizing = "finalizing"
	StatusIdle       = "idle"
	StatusActive     = "active"
	StatusEnded      = "ended"
)

// ProviderResult describes one explicitly requested check.
type ProviderResult struct {
	Kind    string `json:"kind"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}
