package channel

// splitOutboundText cuts text into chunks that each weigh at most limit, where
// weight reports how much one rune costs in the platform's unit (a Telegram
// UTF-16 code unit, a Discord character, a WeCom UTF-8 byte). It prefers to cut
// after a newline in the trailing quarter of a chunk's weight budget so a
// paragraph is not torn in half, while leaving the newline in the earlier chunk.
// Concatenating the returned chunks always reproduces text exactly. Empty text
// yields one empty chunk so callers preserve their single-send behavior.
func splitOutboundText(text string, limit int, weight func(rune) int) []string {
	if text == "" {
		return []string{""}
	}
	if limit <= 0 {
		limit = 1
	}
	if weight == nil {
		weight = func(rune) int { return 1 }
	}
	runes := []rune(text)
	var chunks []string
	for start := 0; start < len(runes); {
		end, total := start, 0
		for end < len(runes) {
			rw := weight(runes[end])
			if rw <= 0 {
				rw = 1
			}
			if end > start && total+rw > limit {
				break
			}
			total += rw
			end++
			if total >= limit {
				break
			}
		}
		cut := end
		softMin := (limit * 3) / 4
		prefixWeight := 0
		for k := start; k < end; k++ {
			rw := weight(runes[k])
			if rw <= 0 {
				rw = 1
			}
			prefixWeight += rw
			if runes[k] == '\n' && prefixWeight >= softMin {
				cut = k + 1
			}
		}
		chunks = append(chunks, string(runes[start:cut]))
		start = cut
	}
	return chunks
}
