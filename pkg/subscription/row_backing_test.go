// row_backing_test.go drives the dispatcher plan 500 installs: only the
// subscription that wrote a row answers for it, a subscription that cannot
// say hides nothing, and a row no subscription wrote is never touched.
package subscription

import (
	"context"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

// rowBackerStub is a plugin subscription that vouches with canned answers.
// answers keys a row id to whether the account may still spend on it; a row
// id missing from the map reads as the zero answer (no quota).
type rowBackerStub struct {
	pluginSubStub
	answers map[string]bool
	known   bool
	asked   [][]state.LLMModel
}

func (s *rowBackerStub) RowsBacked(ctx context.Context, env Env, rows []state.LLMModel) (map[string]bool, bool) {
	s.asked = append(s.asked, rows)
	if !s.known {
		return nil, false
	}
	out := make(map[string]bool, len(rows))
	for _, row := range rows {
		out[strings.TrimSpace(row.ID)] = s.answers[strings.TrimSpace(row.ID)]
	}
	return out, true
}

// rowBackingRows is the table the cases share: two rows the stub wrote, one
// row another subscription wrote, and one a hand added.
func rowBackingRows() []state.LLMModel {
	return []state.LLMModel{
		{ID: "row-a", Provider: "pluga", Model: "model-a", Source: "pluga", SourcePlan: "start-plan"},
		{ID: "row-b", Provider: "pluga", Model: "model-b", Source: "PLUGA", SourcePlan: "start-plan"},
		{ID: "row-c", Provider: "plugb", Model: "model-c", Source: "plugb"},
		{ID: "row-d", Provider: "deepseek", Model: "deepseek-chat", Source: ""},
	}
}

// TestRowsWithoutQuotaDispatchesBySource walks the four answers a dispatcher
// must tell apart: the vouching subscription's spent rows are named, its
// healthy rows are not, a row of another subscription's and a hand-added row
// are never its to answer for, and a subscription that cannot say hides
// nothing at all.
func TestRowsWithoutQuotaDispatchesBySource(t *testing.T) {
	ResetPluginsForTest()
	t.Cleanup(ResetPluginsForTest)
	env := testEnv(t)

	backer := &rowBackerStub{pluginSubStub: pluginSubStub{id: "pluga"}, known: true, answers: map[string]bool{"row-a": false, "row-b": true}}
	plain := pluginSubStub{id: "plugb"} // not a RowBacker
	Register(backer)
	Register(plain)

	// Each is the traversal the registry grew for this seam: the plugin that
	// just registered is the one it reaches.
	seen := map[string]int{}
	Each(func(sub Subscription) bool {
		seen[sub.ID()]++
		return true
	})
	require.Equal(t, 1, seen["pluga"], "Each must reach the registered plugin once")

	spent := RowsWithoutQuota(context.Background(), env.Home, env.DB, rowBackingRows())
	require.Equal(t, map[string]bool{"row-a": true}, spent,
		"only the spent row of the vouching subscription is named; a case-different source is the same subscription")

	// The stub was asked for its own two rows alone — never plugb's, never
	// the hand-added one.
	require.Len(t, backer.asked, 1)
	ids := make([]string, 0, len(backer.asked[0]))
	for _, row := range backer.asked[0] {
		ids = append(ids, strings.TrimSpace(row.ID))
	}
	require.ElementsMatch(t, []string{"row-a", "row-b"}, ids)

	// The subscription has not read the account: nothing is hidden.
	backer.known = false
	require.Nil(t, RowsWithoutQuota(context.Background(), env.Home, env.DB, rowBackingRows()))
}

// TestRowsWithoutQuotaWithoutAVoucher proves the quiet paths: no registry
// entry for the source, and no database to answer from.
func TestRowsWithoutQuotaWithoutAVoucher(t *testing.T) {
	ResetPluginsForTest()
	t.Cleanup(ResetPluginsForTest)
	env := testEnv(t)

	// No subscription serves pluga any more: nothing to vouch, nothing hid.
	require.Nil(t, RowsWithoutQuota(context.Background(), env.Home, env.DB, rowBackingRows()))

	// A nil database names nothing to answer from.
	require.Nil(t, RowsWithoutQuota(context.Background(), env.Home, nil, rowBackingRows()))

	// And an empty table has no row to name.
	backer := &rowBackerStub{pluginSubStub: pluginSubStub{id: "pluga"}, known: true, answers: map[string]bool{}}
	Register(backer)
	require.Nil(t, RowsWithoutQuota(context.Background(), env.Home, env.DB, nil))
}
