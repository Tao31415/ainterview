package transport

import (
	"slices"
	"strings"
	"testing"
)

func TestSentenceBoundaries(t *testing.T) {
	for _, tc := range []struct {
		deltas []string
		want   []string
	}{
		{[]string{"请举例说明。", "尾句"}, []string{"请举例说明。", "尾句"}},
		{[]string{"他问：“如何", "选择？！", "” 然后呢；再谈谈！\n", "未完"}, []string{"他问：“如何选择？！”", "然后呢；", "再谈谈！", "未完"}},
		{[]string{"Dr. Li, e.g. v3.", "14，A.B.C. 不切;Yes!\r\n\n再来?"}, []string{"Dr. Li, e.g. v3.14，A.B.C. 不切;", "Yes!", "再来?"}},
		{[]string{" \r\n  ", "很长，" + strings.Repeat("长", 500)}, []string{"很长，" + strings.Repeat("长", 500)}},
		{[]string{" \n", "。！？\n"}, nil},
	} {
		var s sentences
		var got []string
		for _, d := range tc.deltas {
			got = append(got, s.push(d, false)...)
		}
		got = append(got, s.push("", true)...)
		if !slices.Equal(got, tc.want) {
			t.Errorf("split %q = %q, want %q", tc.deltas, got, tc.want)
		}
	}
	var s sentences
	if !slices.Equal(s.push("首句。", false), []string{"首句。"}) {
		t.Fatal("held complete first sentence")
	}
}
