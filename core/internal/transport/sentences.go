package transport

import (
	"strings"
	"unicode"
)

// A provider delta is not a sentence. A full stop in an abbreviation or a
// decimal is left alone. Keep an open quotation across deltas so its closing
// mark can travel with the sentence. Never hold an ordinary completed clause
// waiting for a token that the model may not send for seconds.
type sentences struct {
	pending  strings.Builder
	closing  []rune
	boundary bool
	content  bool
}

var quotePairs = map[rune]rune{
	'“': '”', '‘': '’', '「': '」', '『': '』', '（': '）', '【': '】', '《': '》', '(': ')', '[': ']', '"': '"',
}

func (s *sentences) push(delta string, final bool) []string {
	var out []string
	emit := func() {
		if text := strings.TrimSpace(s.pending.String()); text != "" && s.content {
			out = append(out, text)
		}
		s.pending.Reset()
		s.boundary = false
		s.content = false
	}
	for _, ch := range delta {
		end := strings.ContainsRune("。！？!?；;\r\n", ch)
		n := len(s.closing)
		closeQuote := n > 0 && ch == s.closing[n-1]
		closer := closeQuote || strings.ContainsRune("”’」』）】》)]", ch)
		if s.boundary && !end && !closer && !unicode.IsSpace(ch) {
			emit()
		}
		if closeQuote {
			s.closing = s.closing[:n-1]
		} else if close, ok := quotePairs[ch]; ok {
			s.closing = append(s.closing, close)
		}
		if !s.content && (end || closer || unicode.IsSpace(ch)) {
			continue
		}
		s.pending.WriteRune(ch)
		if end {
			s.boundary = true
		} else if !unicode.IsSpace(ch) {
			s.content = true
		}
	}
	if final || (s.boundary && len(s.closing) == 0) {
		emit()
	}
	return out
}
