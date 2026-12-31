// Package agentws implements the external agent WebSocket RPC protocol
// served by forebrain gateway (plan 649). The Java caller speaks protocol
// version 4 with a fixed frame and stream shape; this package maps those
// frames onto forebrain sessions, runs and primary-agent workspaces.
//
// File groups:
//   - codec.go: req/res/event frames, raw id echo, closed error-code set with
//     details.reason discrimination.
//   - conn.go: gorilla socket lifecycle, connect handshake, token auth in
//     connect params, SetReadLimit, protocol ping/pong, async dispatch.
//   - dedup.go: DB-truth run id admission and terminal frame mapping.
//   - agent_rpc.go: agent run and chat.abort handlers (session serial queue,
//     shared per-session DB poller, event translation, watchdog).
//
// The package never imports package gateway; gateway injects seams through
// Deps, and cross-replica truth lives in the shared state database.
package agentws
