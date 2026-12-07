// Package minimax implements the MiniMax M plan subscription: the OAuth 2.0
// device-code sign-in two first-party clients use, the credential file, the
// transport that stamps the client identity the plan is billed through, the
// model listing, and the plan's remaining quota.
//
// # Two sign-ins, both spending the same M plan
//
// MiniMax sells one subscription (the M plan, whose API reports itself as the
// "token plan") and two first-party clients reach it, with different grants and
// different inference roots:
//
//   - IdentityCode is MiniMax Code, the agent app. It signs in with client id
//     mcode-public for the agent.default scope and the agent-backend audience,
//     and its inference goes to the agent backend
//     (https://agent.minimax.io/mavis/api/v1/llm/v1/messages). That backend
//     admits the client by the identity it announces, which is why Transport
//     rewrites the headers below.
//   - IdentityPlan is the MiniMax CLI ("mmx") grant: the public client id
//     659cf4c1-… for the openid/profile/coding_plan scopes, against the
//     open platform's Anthropic-compatible surface
//     (https://api.minimax.io/anthropic/v1/messages). This is the route the
//     vendor documents for third-party tools, so no identity header is forged
//     beyond the User-Agent the grant belongs to.
//
// Both are offered per region: the two account systems are separate
// (account.minimax.io with agent.minimax.io / api.minimax.io for the
// international site, account.minimax.cn with agent.minimax.cn /
// api.minimax.cn for China), a login belongs to one of them, and the domestic
// CLI grant lives on its own host (account.minimaxi.com).
//
// # The two token endpoints answer in two shapes
//
// The account server replies with the standard RFC 8628 device payload
// (device_code, expires_in seconds, interval seconds, verification_uri) for
// mcode-public and with its older account shape for the CLI client
// (user_code labelled device_code-less polling, expired_in as an absolute Unix
// millisecond deadline, interval in milliseconds). requestDeviceCode and
// expiryFrom read both, exactly as the official clients do, because which shape
// arrives is the server's choice, not the caller's.
//
// # Identity headers (the part this package forges)
//
// A Code request carries what buildLocalProviderHeaders sends upstream:
// Authorization: Bearer <login token>, x-api-key: sk-xxx (the placeholder the
// official client passes to its Anthropic transport), User-Agent: MiniMaxAgent,
// X-Mavis-Session-Id (this conversation), X-Mavis-Agent-Id (main) and
// X-Mavis-Timezone-Offset. The gateway's turn labels (X-Mavis-Turn-Id,
// X-Mavis-Turn-Phase, values initial/iteration/compaction) are metrics the
// caller would have to invent here — this client makes one call per round and
// cannot tell an initial call from an iteration — so they are not sent; a
// missing label is a missing diagnostic, never a rejected request.
//
// A Plan request carries Authorization only, the way the CLI sends it: that
// surface treats x-api-key as the API-key credential, so Transport removes the
// header the Anthropic SDK would otherwise set from the placeholder.
package minimax
