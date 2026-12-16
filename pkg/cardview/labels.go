// The card's label vocabulary: the closed set of words a facts-first card
// head can carry, and the audit point the golden copy is pinned against.
package cardview

import (
	"sort"

	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// Labels is the closed set of words a card head can carry when it renders
// from facts: the action vocabulary, the status words and the reason keys.
// The golden copy in pkg/tool/testdata/card_labels.json is what the web's
// locale tables read, so a new label here fails that side's test until it has
// the words. This package adds no words of its own — a label enters the set
// through pkg/tool's own derivation, and this slice is the one cross-surface
// audit point for it.
func Labels() []string {
	labels := tool.CardFactsLabels()
	sort.Strings(labels)
	out := labels[:0]
	for i, label := range labels {
		if i > 0 && labels[i-1] == label {
			continue
		}
		out = append(out, label)
	}
	return out
}
