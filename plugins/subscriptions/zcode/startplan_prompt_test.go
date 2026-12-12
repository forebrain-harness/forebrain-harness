// startplan_prompt_test.go pins the official sections and the metadata the
// Start Plan requests are built from. The two sections are the vendor's
// client gate: their hashes are golden values read off ZCode 4.2.0, and a
// hash that moved means the gate refuses every Start Plan request until the
// constants are put back.
//
// Every value in here is synthetic; no real endpoint is contacted.
package zcode

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// TestStartPlanPromptSectionsMatchZCode420 pins the two official system
// sections byte for byte with the hashes ZCode 4.2.0 answers the gate with.
func TestStartPlanPromptSectionsMatchZCode420(t *testing.T) {
	sections := []struct {
		name string
		text string
		sha  string
	}{
		{"startPlanCLIPrefix", startPlanCLIPrefix, "7779642ea44a46963bcdc9c151aa95d4761f17182929e41cb5bff571110af440"},
		{"startPlanIdentity", startPlanIdentity, "aac4ba4cc7b555b3a32704850028e242a6e3045df91d7970f04d18c378e57f40"},
	}
	for _, section := range sections {
		digest := sha256.Sum256([]byte(section.text))
		if got := hex.EncodeToString(digest[:]); got != section.sha {
			t.Errorf("%s = %q (sha256 %s), want sha256 %s — one byte off means the vendor's gate refuses every Start Plan request", section.name, section.text, got, section.sha)
		}
	}
	if got := len(startPlanCLIPrefix); got != 35 {
		t.Errorf("startPlanCLIPrefix holds %d bytes, want 35", got)
	}
	if !strings.HasPrefix(startPlanIdentity, "\n") || strings.HasSuffix(startPlanIdentity, "\n") {
		t.Errorf("startPlanIdentity opens with %q and ends with %q, want a leading newline and no trailing one", startPlanIdentity[:1], startPlanIdentity[len(startPlanIdentity)-1:])
	}
}

// TestStartPlanMetadataUserIDCarriesTheOfficialMembers pins the compact
// user_id payload: the device id, the empty account uuid and the session,
// in the official order, with nothing else.
func TestStartPlanMetadataUserIDCarriesTheOfficialMembers(t *testing.T) {
	want := `{"device_id":"dev-1","account_uuid":"","session_id":"sess-9"}`
	if got := startPlanMetadataUserID("dev-1", "sess-9"); got != want {
		t.Errorf("startPlanMetadataUserID = %s, want %s", got, want)
	}
}
