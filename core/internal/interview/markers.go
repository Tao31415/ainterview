package interview

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const MarkerInstruction = "Wrap each actual question in <q>...</q>, each follow-up in <followup>...</followup>. Use separate tags for separate questions. Leave all other speech untagged.\n"

// Span uses half-open Unicode code point offsets in the unmarked message.
type Span struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Kind  string `json:"kind"`
}

type Markers struct {
	tail          string
	open          string
	start, offset int
	invalid       bool
	spans         []Span
}

// token distinguishes reserved control words from comparisons and unrelated
// literal text. Bound the amount held while waiting for the end of a bad tag.
func token(s string, final bool) (length int, kind string, closing, invalid, wait bool) {
	body := s[1:]
	if strings.HasPrefix(body, "/") {
		closing = true
		body = body[1:]
	}
	lower := strings.ToLower(body[:min(len(body), 9)])
	for _, name := range []string{"q", "followup"} {
		if len(lower) < len(name) && strings.HasPrefix(name, lower) {
			if !final {
				return 0, "", false, false, true
			}
			if len(s) > 1 {
				return len(s), "", false, true, false
			}
			break
		}
		if !strings.HasPrefix(lower, name) {
			continue
		}
		rest := body[len(name):]
		if strings.HasPrefix(rest, ">") {
			kind = "question"
			if name == "followup" {
				kind = "followup"
			}
			return len(s) - len(rest) + 1, kind, closing, body[:len(name)] != name, false
		}
		if len(rest) > 0 && !strings.ContainsAny(rest[:1], " /\t\r\n") {
			break
		}
		if end := strings.IndexAny(rest, "<>"); end >= 0 {
			if rest[end] == '>' {
				end++
			}
			return len(s) - len(rest) + end, "", false, true, false
		}
		if !final && len(s) <= 128 {
			return 0, "", false, false, true
		}
		return len(s), "", false, true, false
	}
	return 0, "", false, false, false
}

// Push buffers only potential control tokens. A sentence can play before the
// model finishes the enclosing question, including inside a split end tag.
func (m *Markers) Push(delta string, final bool) string {
	s := m.tail + delta
	m.tail = ""
	var out strings.Builder
	for len(s) > 0 {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			i = len(s)
		}
		out.WriteString(s[:i])
		m.offset += utf8.RuneCountInString(s[:i])
		s = s[i:]
		if len(s) == 0 {
			break
		}
		n, kind, closing, bad, wait := token(s, final)
		if wait {
			m.tail = s
			break
		}
		if n == 0 {
			out.WriteByte('<')
			m.offset++
			s = s[1:]
			continue
		}
		s = s[n:]
		if bad {
			m.invalid = true
			continue
		}
		if !closing {
			if m.open != "" {
				m.invalid = true
			}
			m.open = kind
			m.start = m.offset
		} else {
			if m.open != kind || m.offset == m.start {
				m.invalid = true
			}
			m.spans = append(m.spans, Span{m.start, m.offset, kind})
			m.open = ""
		}
	}
	return out.String()
}

// A broken marker invalidates the proposed partition, never the transcript.
// An unmarked greeting or acknowledgement leaves the previous question open.
func (m *Markers) Spans(text string, opening bool) []Span {
	r := []rune(text)
	if len(r) == 0 || strings.TrimSpace(text) == "" {
		return nil
	}
	var result []Span
	last := 0
	for _, span := range m.spans {
		if span.Start < last || span.End > len(r) {
			m.invalid = true
			break
		}
		if suspicious(string(r[last:span.Start])) {
			m.invalid = true
		}
		last = span.End
		for span.Start < span.End && unicode.IsSpace(r[span.Start]) {
			span.Start++
		}
		for span.End > span.Start && unicode.IsSpace(r[span.End-1]) {
			span.End--
		}
		if span.Start == span.End {
			m.invalid = true
		} else if multipleQuestions(r[span.Start:span.End]) {
			// One tag does not establish which of two questions was
			// answered. Keep the exact range for manual review.
			span.Kind = "candidate"
		}
		result = append(result, span)
	}
	if !m.invalid && m.open == "" {
		if len(result) > 0 && !suspicious(string(r[last:])) {
			return result
		}
		if len(result) == 0 {
			if opening && strings.Count(text, "?")+strings.Count(text, "？") <= 1 {
				return []Span{{0, len(r), "question"}}
			}
			if !opening && !suspicious(text) {
				return nil
			}
		}
	}
	return []Span{{0, len(r), "candidate"}}
}

// Count question endings separated by words, not repeated punctuation.
func multipleQuestions(text []rune) bool {
	asked, words := false, false
	for _, r := range text {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			words = true
		case (r == '?' || r == '？') && words:
			if asked {
				return true
			}
			asked, words = true, false
		}
	}
	return false
}

func suspicious(s string) bool {
	if strings.ContainsAny(s, "?？") {
		return true
	}
	s = strings.ToLower(s)
	for _, hint := range []string{"请介绍", "请说", "请讲", "请谈", "请描述", "请解释", "为什么", "如何", "怎么", "能否", "tell me about", "please describe", "can you", "could you"} {
		if strings.Contains(s, hint) {
			return true
		}
	}
	return false
}
