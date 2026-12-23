package transport

// FrameType identifies the kind of a text frame carried over the duplex channel.
type FrameType string

// Control commands sent from the UI to the Core.
const (
	FrameSessionStart FrameType = "session.start"
	FrameSessionEnd   FrameType = "session.end"
	FrameChatSend     FrameType = "chat.send"
)

// Events sent from the Core to the UI.
const (
	FrameHello         FrameType = "hello"
	FrameSessionStatus FrameType = "session.status"
	FrameSessionIdle   FrameType = "session.idle"
	FrameLLMDelta      FrameType = "llm.delta"
	FrameLLMEnd        FrameType = "llm.done"
	FrameAsrResult    FrameType = "asr.result"
	FrameBargeIn       FrameType = "barge-in"
	FrameError         FrameType = "error"
)

// Envelope is the JSON-serializable text frame exchanged over the channel.
// Audio is carried as binary frames and is not part of this envelope; the
// audio frame types are reserved for a later slice.
type Envelope struct {
	Type FrameType `json:"type"`
	Data any       `json:"data,omitempty"`
}

// SessionStatus is the payload of a session.status event.
type SessionStatus struct {
	Status string `json:"status"`
}

// ErrorPayload is the payload of an error event.
type ErrorPayload struct {
	Message string `json:"message"`
}

// ChatSendData is the payload of a chat.send control frame.
type ChatSendData struct {
	Text string `json:"text"`
}

// LLMDeltaData is the payload of an llm.delta event (a streamed fragment).
type LLMDeltaData struct {
	Text string `json:"text"`
}

// AsrResultData is the payload of an asr.result event (a completed utterance
// transcript).
type AsrResultData struct {
	Text string `json:"text"`
}

// Session status values.
const (
	StatusIdle    = "idle"
	StatusActive  = "active"
	StatusEnded   = "ended"
)
