package minimax

import (
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// Identity names which first-party client a sign-in belongs to. The two spend
// the same subscription through different grants and different inference roots;
// see the package comment.
type Identity string

const (
	// IdentityCode is MiniMax Code: the agent app's device flow
	// (mcode-public / agent.default / agent-backend) and its agent backend.
	IdentityCode Identity = "mcode"
	// IdentityPlan is the MiniMax CLI ("mmx") grant for third-party tools:
	// the open-platform API key scopes and the Anthropic-compatible surface.
	IdentityPlan Identity = "mplan"
)

// Region names one of the two account systems. A login belongs to exactly one.
type Region string

const (
	RegionGlobal Region = "global"
	RegionCN     Region = "cn"
)

const (
	// codeClientID / codeScope / codeAudience are MiniMax Code's public
	// client, the one scope it asks for and the audience its token is minted
	// for. The official client sends all three on the device request and
	// replays scope and audience on a refresh.
	codeClientID = "mcode-public"
	codeScope    = "agent.default"
	codeAudience = "agent-backend"

	// planClientID / planScope are the MiniMax CLI's public client and
	// scopes. There is no audience on this grant.
	planClientID = "659cf4c1-615c-45f6-a5f6-4bf15eb476e5"
	planScope    = "openid profile coding_plan"

	// UserAgentCode is the product identity the official agent client sends
	// on its inference requests; the agent backend attributes the call (and
	// the plan it bills) by it.
	UserAgentCode = "MiniMaxAgent"
	// UserAgentPlanPrefix is how the CLI names itself ("mmx-cli/<version>").
	UserAgentPlanPrefix = "mmx-cli/"

	// PlaceholderAPIKey is the x-api-key the official agent client hands its
	// Anthropic transport. The login is the credential; this value is not.
	PlaceholderAPIKey = "sk-xxx"

	// CredentialsSuffix is the login file's extension.
	CredentialsSuffix = ".json"
)

// accountHosts, inferenceHosts and quotaURLs are the endpoints of one
// identity in one region. They are variables so a test can point the whole
// package — login included — at one httptest server.
var (
	accountHosts = map[Identity]map[Region]string{
		IdentityCode: {
			RegionGlobal: "https://account.minimax.io",
			RegionCN:     "https://account.minimax.cn",
		},
		IdentityPlan: {
			RegionGlobal: "https://account.minimax.io",
			// The domestic CLI grant is issued by the open platform's own
			// account host, not the agent account.
			RegionCN: "https://account.minimaxi.com",
		},
	}
	// inferenceHosts is what a provider row's base_url carries. The Anthropic
	// Messages client appends "/v1/messages" to it.
	inferenceHosts = map[Identity]map[Region]string{
		IdentityCode: {
			RegionGlobal: "https://agent.minimax.io/mavis/api/v1/llm",
			RegionCN:     "https://agent.minimax.cn/mavis/api/v1/llm",
		},
		IdentityPlan: {
			RegionGlobal: "https://api.minimax.io/anthropic",
			RegionCN:     "https://api.minimax.cn/anthropic",
		},
	}
	// matrixOrigins is where the Code grant's own account API lives: the
	// identity read that names a login (see AccountName). The official client
	// asks the same host in each build, so the domestic row asks the domestic
	// origin even though its inference root is a different host.
	matrixOrigins = map[Identity]map[Region]string{
		IdentityCode: {
			RegionGlobal: "https://agent.minimax.io",
			RegionCN:     "https://agent.minimaxi.com",
		},
	}
	// quotaURLs reads the plan's remaining allowance. The two clients read it
	// on different hosts, and both report the same model_remains body.
	quotaURLs = map[Identity]map[Region]string{
		IdentityCode: {
			RegionGlobal: "https://platform.minimax.io/v1/api/openplatform/coding_plan/remains",
			RegionCN:     "https://www.minimaxi.com/v1/api/openplatform/coding_plan/remains",
		},
		IdentityPlan: {
			RegionGlobal: "https://api.minimax.io/v1/token_plan/remains",
			RegionCN:     "https://api.minimax.cn/v1/token_plan/remains",
		},
	}
)

// AccountBase is the authorization server of a sign-in.
func AccountBase(ident Identity, region Region) string {
	return lookupHost(accountHosts, ident, region)
}

// InferenceBase is the base URL a model row points at: the Anthropic Messages
// client appends "/v1/messages", and the CLI grant's FetchModels appends
// "/v1/models".
func InferenceBase(ident Identity, region Region) string {
	return lookupHost(inferenceHosts, ident, region)
}

// modelConfigURL is the official model catalog snapshot the MiniMax Code client
// syncs (GET <agent origin>/mavis/api/v1/models?region=<cn|en>&buildEnv=prod).
// It is the authority for which models that client offers and in what order;
// empty for a grant that publishes no snapshot.
func modelConfigURL(ident Identity, region Region) string {
	if ident != IdentityCode {
		return ""
	}
	base := InferenceBase(ident, region)
	if base == "" {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	regionValue := "en"
	if region == RegionCN {
		regionValue = "cn"
	}
	query := url.Values{}
	query.Set("region", regionValue)
	query.Set("buildEnv", "prod")
	u.Path = "/mavis/api/v1/models"
	u.RawQuery = query.Encode()
	u.Fragment = ""
	return u.String()
}

// QuotaURL is where the plan's remaining allowance is read.
func QuotaURL(ident Identity, region Region) string { return lookupHost(quotaURLs, ident, region) }

// MatrixBase is the account API origin of a first-party identity; empty when
// the grant publishes no such API (the CLI grant lives on the open platform).
func MatrixBase(ident Identity, region Region) string {
	return lookupHost(matrixOrigins, ident, region)
}

func lookupHost(table map[Identity]map[Region]string, ident Identity, region Region) string {
	if byRegion, ok := table[ident]; ok {
		if host := byRegion[region]; host != "" {
			return host
		}
	}
	return ""
}

// ClientID, Scope and Audience are the grant a sign-in starts under.
func ClientID(ident Identity) string {
	if ident == IdentityPlan {
		return planClientID
	}
	return codeClientID
}

// Scope is the space-joined scope list the grant asks for.
func Scope(ident Identity) string {
	if ident == IdentityPlan {
		return planScope
	}
	return codeScope
}

// Audience is the token audience, empty for the grant that mints none.
func Audience(ident Identity) string {
	if ident == IdentityCode {
		return codeAudience
	}
	return ""
}

// ProviderID is the provider id configuration, model rows and a subscription's
// own source carry for one sign-in.
func ProviderID(ident Identity, region Region) string {
	id := string(ident)
	if region == RegionCN {
		id += "-cn"
	}
	return "minimax-" + id
}

// ProviderIDs lists every provider id this package serves, in display order.
func ProviderIDs() []string {
	return []string{
		ProviderID(IdentityCode, RegionGlobal),
		ProviderID(IdentityCode, RegionCN),
		ProviderID(IdentityPlan, RegionGlobal),
		ProviderID(IdentityPlan, RegionCN),
	}
}

// ParseProvider splits a provider id back into the sign-in it belongs to.
func ParseProvider(provider string) (Identity, Region, bool) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	rest, ok := strings.CutPrefix(provider, "minimax-")
	if !ok {
		return "", "", false
	}
	region := RegionGlobal
	if base, cut := strings.CutSuffix(rest, "-cn"); cut {
		rest, region = base, RegionCN
	}
	switch Identity(rest) {
	case IdentityCode, IdentityPlan:
		return Identity(rest), region, true
	}
	return "", "", false
}

// CredentialsFile is the login file's name for one provider id (which already
// carries the vendor prefix), resolved against FOREBRAIN_HOME.
func CredentialsFile(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + CredentialsSuffix
}

// DefaultPath is where one sign-in's credentials live under home.
func DefaultPath(home, provider string) string {
	return filepath.Join(home, CredentialsFile(provider))
}

// clientVersion is the build version announced by the CLI grant's User-Agent.
// The composition root installs home.Version at startup: pkg/llm is Layer 0 and
// pkg/home is Layer 1, so this package cannot read it directly.
var clientVersion atomic.Pointer[string]

// SetClientVersion installs the version stamped into UserAgent("plan").
func SetClientVersion(version string) {
	version = strings.TrimSpace(version)
	if version == "" {
		clientVersion.Store(nil)
		return
	}
	clientVersion.Store(&version)
}

// UserAgent is the identity a request announces. The plan grant names the CLI;
// the Code grant names the agent product.
func UserAgent(ident Identity) string {
	version := "dev"
	if p := clientVersion.Load(); p != nil {
		version = *p
	}
	if ident == IdentityPlan {
		return UserAgentPlanPrefix + version
	}
	return UserAgentCode
}
