package session

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Message is one persisted utterance or interviewer reply.
type Message struct {
	Role    string
	Content string
}

type turn struct {
	Message
	size  int
	first bool
}

// Session is a bounded projection of one session's ordered SQLite messages.
// Keep enough recent text for even an empty system prompt. The actual prompt
// and any further eviction are determined independently for each request.
type Session struct {
	window    int // optional additional message cap; zero uses only the rune budget
	recent    []turn
	size      int
	anchor    string
	older     []string
	olderSize int
}

func NewSession(window int) *Session {
	return &Session{window: window}
}

func (s *Session) Reset() {
	*s = Session{window: s.window}
}

func (s *Session) AddMessage(role, content string) {
	first := role == "user" && s.anchor == "" && strings.TrimSpace(content) != ""
	if first {
		s.anchor = firstAnchor(content)
	}
	// A single answer can exceed the whole budget. Preserve its full size
	// for clipping decisions without retaining the full backing string.
	n := utf8.RuneCountInString(content)
	if n > InputLimit {
		content = clip(content, InputLimit)
	}
	s.recent = append(s.recent, turn{Message{role, content}, n, first})
	s.size += max(1, n)
	for len(s.recent) > 1 && (s.size > InputLimit || (s.window > 0 && len(s.recent) > s.window)) {
		old := s.recent[0]
		s.recent[0] = turn{}
		s.recent = s.recent[1:]
		s.size -= max(1, old.size)
		if !old.first {
			line := old.excerpt()
			s.older = append(s.older, line)
			s.olderSize += utf8.RuneCountInString(line) + 1
			for s.olderSize > ordinaryLimit {
				s.olderSize -= utf8.RuneCountInString(s.older[0]) + 1
				s.older[0] = ""
				s.older = s.older[1:]
			}
		}
	}
}

// Context freezes the projection before an asynchronous reply. The next
// commit, interruption or session reset cannot mutate the in-flight view.
type Context struct {
	recent []turn
	anchor string
	older  []string
}

func (s *Session) BuildContext() Context {
	return Context{slices.Clone(s.recent), s.anchor, slices.Clone(s.older)}
}
