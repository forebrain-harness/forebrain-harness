package gateway

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A pending MCP authorization the user abandoned is never taken, so the table
// must not keep it: an entry past its expiry is dropped when the next one goes
// in.
func TestMCPPKCEPutPrunesExpiredEntries(t *testing.T) {
	s := &Server{}
	now := time.Now().Unix()
	s.mcpPKCEPut("expired", gatewayMcpPKCE{ServerName: "s", CodeVerifier: "v-old", ExpiresUnix: now - 10})
	s.mcpPKCEPut("live", gatewayMcpPKCE{ServerName: "s", CodeVerifier: "v-live", ExpiresUnix: now + 900})
	s.mcpPKCEPut("fresh", gatewayMcpPKCE{ServerName: "s", CodeVerifier: "v-fresh", ExpiresUnix: now + 900})

	_, ok := s.mcpPKCETake("expired")
	require.False(t, ok, "an expired authorization must not survive a later put")
	got, ok := s.mcpPKCETake("live")
	require.True(t, ok)
	require.Equal(t, "v-live", got.CodeVerifier)
	got, ok = s.mcpPKCETake("fresh")
	require.True(t, ok)
	require.Equal(t, "v-fresh", got.CodeVerifier)
}

// Even without expiries the table is bounded: the entry closest to expiring is
// evicted once the cap is reached, so a process that keeps starting flows can
// never grow it without limit.
func TestMCPPKCEPutCapsTableLength(t *testing.T) {
	s := &Server{}
	now := time.Now().Unix()
	state := func(i int) string { return fmt.Sprintf("state-%03d", i) }
	for i := 0; i < mcpPKCEStateCap+2; i++ {
		s.mcpPKCEPut(state(i), gatewayMcpPKCE{
			CodeVerifier: fmt.Sprintf("v-%03d", i),
			ExpiresUnix:  now + 900 + int64(i),
		})
	}
	require.Len(t, s.mcpOAuthPKCE, mcpPKCEStateCap)
	for _, evicted := range []int{0, 1} {
		_, ok := s.mcpPKCETake(state(evicted))
		require.False(t, ok, "entry %d expires first and is evicted", evicted)
	}
	got, ok := s.mcpPKCETake(state(mcpPKCEStateCap + 1))
	require.True(t, ok, "the newest entry survives")
	require.Equal(t, fmt.Sprintf("v-%03d", mcpPKCEStateCap+1), got.CodeVerifier)
}
