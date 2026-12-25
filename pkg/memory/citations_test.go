package memory

import (
	"strings"
	"testing"
)

func TestStripAndParseCitations(t *testing.T) {
	in := "answer<oai-mem-citation>\n<citation_entries>\nMEMORY.md:1-2|note=[summary]\nrollout_summaries/run.md:10-12|note=[details]\n</citation_entries>\n<rollout_ids>\nfirst\nsecond\nfirst\n</rollout_ids>\n</oai-mem-citation>"
	visible, citation := StripAndParseCitations(in)
	if visible != "answer" {
		t.Fatalf("visible = %q", visible)
	}
	if citation == nil || len(citation.Entries) != 2 || citation.Entries[0].Path != "MEMORY.md" || citation.Entries[1].LineStart != 10 {
		t.Fatalf("entries = %#v", citation)
	}
	if len(citation.RolloutIDs) != 2 || citation.RolloutIDs[0] != "first" || citation.RolloutIDs[1] != "second" {
		t.Fatalf("rollout ids = %#v", citation.RolloutIDs)
	}
}

func TestCitationParserPreservesRawIDStrings(t *testing.T) {
	parsed := ParseMemoryCitation([]string{"<rollout_ids>\n  raw-id  \nraw-id\n  raw-id  \n</rollout_ids>"})
	if parsed == nil || len(parsed.RolloutIDs) != 2 || parsed.RolloutIDs[0] != "  raw-id  " || parsed.RolloutIDs[1] != "raw-id" {
		t.Fatalf("raw ids=%#v", parsed)
	}
}

func TestCitationParserSupportsLegacyThreadIDsAndPrefersRollouts(t *testing.T) {
	legacy := ParseMemoryCitation([]string{"<thread_ids>\nfirst\nsecond\n</thread_ids>"})
	if legacy == nil || len(legacy.RolloutIDs) != 2 || legacy.RolloutIDs[0] != "first" {
		t.Fatalf("legacy ids = %#v", legacy)
	}
	preferred := ParseMemoryCitation([]string{"<rollout_ids>\ncurrent\n</rollout_ids><thread_ids>\nlegacy\n</thread_ids>"})
	if preferred == nil || len(preferred.RolloutIDs) != 1 || preferred.RolloutIDs[0] != "current" {
		t.Fatalf("preferred ids = %#v", preferred)
	}
}

func TestValidMemoryCitationThreadIDsFiltersCanonicalizesAndDeduplicates(t *testing.T) {
	citation := &MemoryCitation{RolloutIDs: []string{
		"not-a-uuid",
		"550E8400-E29B-41D4-A716-446655440000",
		"550e8400-e29b-41d4-a716-446655440000",
		"6ba7b8109dad11d180b400c04fd430c8",
	}}
	got := ValidMemoryCitationThreadIDs(citation)
	if len(got) != 2 || got[0] != "550e8400-e29b-41d4-a716-446655440000" || got[1] != "6ba7b810-9dad-11d1-80b4-00c04fd430c8" {
		t.Fatalf("valid ids = %#v", got)
	}
}

func TestCitationParserRejectsUnsupportedBodies(t *testing.T) {
	for _, body := range []string{
		`{"rollout_ids":["thread"]}`,
		"thread",
	} {
		if parsed := ParseMemoryCitation([]string{body}); parsed != nil {
			t.Fatalf("unsupported body parsed: %q => %#v", body, parsed)
		}
	}
}

func TestStripAndParseCitationsNoCitation(t *testing.T) {
	visible, citation := StripAndParseCitations("plain answer")
	if visible != "plain answer" || citation != nil {
		t.Fatalf("visible=%q citation=%#v", visible, citation)
	}
}

func TestCitationStreamFilterAcrossChunkBoundaries(t *testing.T) {
	var filter CitationStreamFilter
	var visible strings.Builder
	for _, chunk := range []string{"Hello <oai-mem-", "citation><rollout_ids>\ns1\n</rollout_ids></oai-mem-", "citation> world"} {
		visible.WriteString(filter.Push(chunk))
	}
	visible.WriteString(filter.Finish())
	if visible.String() != "Hello  world" {
		t.Fatalf("visible = %q", visible.String())
	}
}

func TestCitationStreamFilterEOFBehavior(t *testing.T) {
	var partial CitationStreamFilter
	if visible := partial.Push("hello <oai-mem-") + partial.Finish(); visible != "hello <oai-mem-" {
		t.Fatalf("partial opening tag visible = %q", visible)
	}
	var open CitationStreamFilter
	if visible := open.Push("hello <oai-mem-citation>\n<citation_entries>\nMEMORY.md:1-2|note=[x") + open.Finish(); visible != "hello " {
		t.Fatalf("unterminated citation block visible = %q", visible)
	}
	// The answer named the tag instead of starting a block: it is prose, and
	// cutting it at the tag deleted the rest of a finished answer.
	var prose CitationStreamFilter
	if visible := prose.Push("修复后模型只回 `<oai-mem-citation>` 时回合会正常结束") + prose.Finish(); visible != "修复后模型只回 `<oai-mem-citation>` 时回合会正常结束" {
		t.Fatalf("prose naming the tag visible = %q", visible)
	}
}

// A finished answer that quotes the citation tag in prose must reach the
// transcript whole: everything between and after those tags is the model's own
// text. The session of 2026-12-25 wrote exactly this shape — an opening tag in
// one sentence, a complete pair in a code span, and a closing tag named later —
// and the harvester ate the text up to the next closing tag as one block.
func TestStripAndParseCitationsKeepsProseMentionOfTag(t *testing.T) {
	in := "结尾没有 `<oai-mem-citation>`，却带了一个多余的工具调用；下一轮输出了 `<oai-mem-citation>…</oai-mem-citation>`（每次 335–417 字符）。补充说明：修复后模型只回 `<oai-mem-citation>` 时回合会正常结束、不再报错（`</oai-mem-citation>` 也同理）。代码侧不再因此打断整轮。"
	visible, citation := StripAndParseCitations(in)
	if visible != in {
		t.Fatalf("visible = %q, want the answer whole", visible)
	}
	if citation != nil {
		t.Fatalf("citation = %#v, want none", citation)
	}
}

// The prose a real block sits next to is still the answer's text, and the block
// itself still strips and parses.
func TestStripAndParseCitationsKeepsProseAroundARealBlock(t *testing.T) {
	in := "只回 `<oai-mem-citation>` 时回合正常结束。\n<oai-mem-citation>\n<citation_entries>\nMEMORY.md:1-2|note=[x]\n</citation_entries>\n<rollout_ids>\nfirst\n</rollout_ids>\n</oai-mem-citation>\n收尾。"
	visible, citation := StripAndParseCitations(in)
	if visible != "只回 `<oai-mem-citation>` 时回合正常结束。\n\n收尾。" {
		t.Fatalf("visible = %q", visible)
	}
	if citation == nil || len(citation.Entries) != 1 || citation.Entries[0].Path != "MEMORY.md" || len(citation.RolloutIDs) != 1 {
		t.Fatalf("citation = %#v", citation)
	}
}

func TestStripAndParseCitationsKeepsUnterminatedBlockHidden(t *testing.T) {
	// A block the model started and never finished is still markup: it stays
	// out of the visible text even though nothing in it parses.
	in := "answer<oai-mem-citation>\n<citation_entries>\nMEMORY.md:1-2|note=[cut"
	if visible, _ := StripAndParseCitations(in); visible != "answer" {
		t.Fatalf("visible = %q", visible)
	}
}
