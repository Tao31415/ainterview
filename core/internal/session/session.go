package session

// Message is a single conversation turn.
type Message struct {
	Role    string // "user" or "assistant"
	Content string
}

// Context is the assembled context for the LLM: a summary of older turns plus
// the recent window of full messages (ADR 0014).
type Context struct {
	Summary  string
	Messages []Message
}

// Session holds a single conversation (single-session first, ADR 0012).
type Session struct {
	messages []Message
	summary  string
	window   int
}

// defaultWindow is the number of recent messages kept in full.
const defaultWindow = 10

// NewSession creates a session that keeps the most recent `window` messages in
// full, folding older turns into a summary.
func NewSession(window int) *Session {
	if window <= 0 {
		window = defaultWindow
	}
	return &Session{window: window}
}

// AddMessage appends a turn, folding the oldest turn into the summary when the
// window overflows.
func (s *Session) AddMessage(role, content string) {
	s.messages = append(s.messages, Message{Role: role, Content: content})
	for len(s.messages) > s.window {
		oldest := s.messages[0]
		s.messages = s.messages[1:]
		s.summary = appendSummary(s.summary, oldest)
	}
}

// BuildContext assembles the summary and the recent window of full messages.
func (s *Session) BuildContext() Context {
	return Context{
		Summary:  s.summary,
		Messages: append([]Message(nil), s.messages...),
	}
}

// Reset clears the conversation, starting a fresh session.
func (s *Session) Reset() {
	s.messages = nil
	s.summary = ""
}

// appendSummary folds one turn into the running summary. Slice 6 uses a simple
// keypoint line; a real LLM-based summarization can replace this later.
func appendSummary(summary string, m Message) string {
	line := m.Role + ": " + truncate(m.Content, 120)
	if summary == "" {
		return line
	}
	return summary + "\n" + line
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
