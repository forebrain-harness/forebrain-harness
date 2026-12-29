package memory

import "testing"

func TestMiddleTokens(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		budget int
		want   string
	}{
		{name: "under budget", input: "short output", budget: 100, want: "short output"},
		{name: "zero", input: "abcdef", budget: 0, want: "…2 tokens truncated…"},
		{name: "small budget", input: "example output", budget: 1, want: "ex…3 tokens truncated…ut"},
		{
			name:   "utf8",
			input:  "😀😀😀😀😀😀😀😀😀😀\nsecond line with text\n",
			budget: 8,
			want:   "😀😀😀😀…8 tokens truncated… line with text\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := MiddleTokens(test.input, test.budget); got != test.want {
				t.Fatalf("MiddleTokens() = %q, want %q", got, test.want)
			}
		})
	}
}

// TestCutReadLinesSnapsToWholeLines holds the read budget to whole lines: no
// line and no rune is ever cut, the marker is a line of its own naming the
// range it hides, and Content is byte-identical to the input while the input
// fits.
func TestCutReadLinesSnapsToWholeLines(t *testing.T) {
	tests := []struct {
		name        string
		value       string
		firstLine   int
		maxTokens   int
		wantContent string
		wantStart   int
		wantFrom    int
		wantTo      int
	}{
		{
			name: "under budget", value: "first\nsecond\n", firstLine: 1, maxTokens: 100,
			wantContent: "first\nsecond\n", wantStart: 1,
		},
		{
			name: "exactly at budget", value: "aaa\nbbb\n", firstLine: 4, maxTokens: 2,
			wantContent: "aaa\nbbb\n", wantStart: 4,
		},
		{
			name: "over budget by one line", value: "aaa\nbbb\nccc\n", firstLine: 1, maxTokens: 2,
			wantContent: "aaa\n…line 2 omitted…\nccc\n", wantStart: 1, wantFrom: 2, wantTo: 2,
		},
		{
			name: "no tail fits", value: "a\nxxxxxxxxxx\n", firstLine: 1, maxTokens: 1,
			wantContent: "a\n…line 2 omitted…\n", wantStart: 1, wantFrom: 2, wantTo: 2,
		},
		{
			name: "no head fits", value: "xxxxxxxxxx\nb\n", firstLine: 1, maxTokens: 1,
			wantContent: "…line 1 omitted…\nb\n", wantStart: 2, wantFrom: 1, wantTo: 1,
		},
		{
			name: "single over-long line", value: "example output", firstLine: 1, maxTokens: 1,
			wantContent: "…line 1 omitted…\n", wantStart: 1, wantFrom: 1, wantTo: 1,
		},
		{
			name: "crlf lines keep their terminator", value: "one\r\ntwo\r\nthree\r\nfour\r\n", firstLine: 1, maxTokens: 3,
			wantContent: "one\r\n…lines 2-3 omitted…\nfour\r\n", wantStart: 1, wantFrom: 2, wantTo: 3,
		},
		{
			name: "wide characters stay whole", value: "汉字行一\n汉字行二\n汉字行三\n", firstLine: 1, maxTokens: 7,
			wantContent: "汉字行一\n…line 2 omitted…\n汉字行三\n", wantStart: 1, wantFrom: 2, wantTo: 2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cut := cutReadLines(test.value, test.firstLine, test.maxTokens)
			if cut.Content != test.wantContent || cut.StartLine != test.wantStart ||
				cut.OmittedFrom != test.wantFrom || cut.OmittedTo != test.wantTo {
				t.Fatalf("cutReadLines() = %#v, want content %q start %d omitted %d-%d",
					cut, test.wantContent, test.wantStart, test.wantFrom, test.wantTo)
			}
		})
	}
}
