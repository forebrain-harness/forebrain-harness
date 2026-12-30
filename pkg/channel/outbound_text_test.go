package channel

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitOutboundText(t *testing.T) {
	runeWeight := func(rune) int { return 1 }
	utf16Weight := func(r rune) int {
		if r > 0xFFFF {
			return 2
		}
		return 1
	}
	byteWeight := func(r rune) int { return utf8.RuneLen(r) }

	t.Run("empty yields one empty chunk", func(t *testing.T) {
		if got := splitOutboundText("", 10, runeWeight); !reflect.DeepEqual(got, []string{""}) {
			t.Fatalf("empty chunks = %#v, want []string{\"\"}", got)
		}
	})
	t.Run("short and exact limit stay one chunk", func(t *testing.T) {
		for _, s := range []string{"abcd", "abcde"} {
			if got := splitOutboundText(s, 5, runeWeight); !reflect.DeepEqual(got, []string{s}) {
				t.Fatalf("split(%q, 5) = %#v, want one chunk", s, got)
			}
		}
	})
	t.Run("limit plus one splits in two", func(t *testing.T) {
		if got := splitOutboundText("abcdef", 5, runeWeight); !reflect.DeepEqual(got, []string{"abcde", "f"}) {
			t.Fatalf("got %#v", got)
		}
	})
	t.Run("hard cut without newline", func(t *testing.T) {
		if got := splitOutboundText("abcdefghij", 4, runeWeight); !reflect.DeepEqual(got, []string{"abcd", "efgh", "ij"}) {
			t.Fatalf("got %#v", got)
		}
	})
	t.Run("utf16 weights", func(t *testing.T) {
		in := strings.Repeat("🙂", 5)
		got := splitOutboundText(in, 4, utf16Weight)
		if !reflect.DeepEqual(got, []string{"🙂🙂", "🙂🙂", "🙂"}) {
			t.Fatalf("utf16 chunks = %#v", got)
		}
	})
	t.Run("utf8 byte weights never split a rune", func(t *testing.T) {
		in := strings.Repeat("汉", 5)
		got := splitOutboundText(in, 8, byteWeight)
		if !reflect.DeepEqual(got, []string{"汉汉", "汉汉", "汉"}) {
			t.Fatalf("byte chunks = %#v", got)
		}
		for _, c := range got {
			if !utf8.ValidString(c) || len(c) > 8 {
				t.Fatalf("invalid or over-budget byte chunk %q (%d bytes)", c, len(c))
			}
		}
	})
	t.Run("newline in trailing quarter cuts after newline", func(t *testing.T) {
		if got := splitOutboundText("aaa\nbbbbbb", 6, runeWeight); !reflect.DeepEqual(got, []string{"aaa\n", "bbbbbb"}) {
			t.Fatalf("newline chunks = %#v", got)
		}
	})
	t.Run("overweight rune is alone and terminates", func(t *testing.T) {
		if got := splitOutboundText("a🙂b", 1, utf16Weight); !reflect.DeepEqual(got, []string{"a", "🙂", "b"}) {
			t.Fatalf("overweight chunks = %#v", got)
		}
	})
	t.Run("nil weight and nonpositive limit fall back safely", func(t *testing.T) {
		if got := splitOutboundText("汉🙂a", 2, nil); !reflect.DeepEqual(got, []string{"汉🙂", "a"}) {
			t.Fatalf("nil weight chunks = %#v", got)
		}
		if got := splitOutboundText("ab", 0, nil); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Fatalf("zero limit chunks = %#v", got)
		}
	})
}
