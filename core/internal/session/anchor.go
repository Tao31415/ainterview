package session

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// These are literal cues, not a semantic classifier. Keep the surrounding
// sentence (including negations) rather than paraphrasing a requirement.
var constraintCue = regexp.MustCompile(`必须|禁止|只能|限制|不得|不能|仅限|不允许|不超过|至少|至多|上限|下限|(?i:\b(must|cannot|only|required|forbidden|at most|at least)\b)`)

// Reserve space for explicit constraints first, then spend the remainder on
// the beginning of the answer. Render in original order without duplicating
// any sentence. Offsets are byte positions at rune boundaries.
func firstAnchor(text string) string {
	if utf8.RuneCountInString(text) <= anchorLimit {
		return text
	}
	type excerpt struct {
		start, end int
		quote      string
	}
	var selected []excerpt
	left, previous, lastEnd := anchorLimit, 0, 0
	for end := 0; end < len(text); {
		r, width := utf8.DecodeRuneInString(text[end:])
		end += width
		if end != len(text) && !strings.ContainsRune("。！？；!?;\n", r) {
			continue
		}
		start := previous
		previous = end
		sentence := text[start:end]
		match := constraintCue.FindStringIndex(sentence)
		if match == nil {
			continue
		}
		// A transcript can be one unpunctuated paragraph. Center the
		// excerpt on the cue if copying from the start would bury it.
		if utf8.RuneCountInString(sentence) > left && utf8.RuneCountInString(sentence[:match[1]]) > left/2 {
			cursor := match[0]
			for range min(48, left/4) {
				if cursor == 0 {
					break
				}
				_, width := utf8.DecodeLastRuneInString(sentence[:cursor])
				cursor -= width
			}
			start += cursor
		}
		if start > lastEnd {
			left-- // reserve an ellipsis for this gap
		}
		lastEnd = end
		part := clip(text[start:end], left)
		selected = append(selected, excerpt{start, end, part})
		left -= utf8.RuneCountInString(part)
		if left < 2 {
			break
		}
	}

	var out strings.Builder
	pos := 0
	for _, e := range selected {
		if pos < e.start {
			gap := clip(text[pos:e.start], left+1)
			out.WriteString(gap)
			left -= utf8.RuneCountInString(gap) - 1
		}
		out.WriteString(e.quote)
		pos = e.end
	}
	out.WriteString(clip(text[pos:], left))
	return out.String()
}
