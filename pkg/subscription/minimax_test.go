package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm/minimax"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// stubMiniMaxAPI replaces the client every step of this subscription drives.
type stubMiniMaxAPI struct {
	loginErr  error
	creds     minimax.Credentials
	models    []minimax.ModelInfo
	modelsErr error
	usage     minimax.Usage
	usageErr  error
}

func (s stubMiniMaxAPI) Load(context.Context) (minimax.Credentials, error) {
	if s.loginErr != nil {
		return minimax.Credentials{}, s.loginErr
	}
	return s.creds, nil
}

func (s stubMiniMaxAPI) FetchModels(context.Context) ([]minimax.ModelInfo, error) {
	return s.models, s.modelsErr
}

func (s stubMiniMaxAPI) FetchUsage(context.Context) (minimax.Usage, error) {
	return s.usage, s.usageErr
}

// stubMiniMax installs one client for a test and restores the seam afterwards.
func stubMiniMax(t *testing.T, api stubMiniMaxAPI) {
	t.Helper()
	previous := minimaxNewAPI
	minimaxNewAPI = func(string, string) (minimaxAPI, error) { return api, nil }
	t.Cleanup(func() { minimaxNewAPI = previous })
}

func minimaxEntry(t *testing.T, provider string) minimaxSignIn {
	t.Helper()
	for _, signIn := range minimaxSignIns {
		if signIn.provider == provider {
			return signIn
		}
	}
	t.Fatalf("no sign-in %q", provider)
	return minimaxSignIn{}
}

func TestMiniMaxProbeReadsTheStoredLoginLocally(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode")

	stubMiniMax(t, stubMiniMaxAPI{creds: minimax.Credentials{AccessToken: "a"}})
	require.Equal(t, turn.SignInCheck{State: turn.SignInUsable}, entry.Probe(context.Background(), Env{Home: "/home"}))

	stubMiniMax(t, stubMiniMaxAPI{loginErr: errors.New("no login")})
	require.Equal(t, turn.SignInCheck{State: turn.SignInMissing}, entry.Probe(context.Background(), Env{Home: "/home"}))
}

func TestMiniMaxStartPublishesTheDeviceCode(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mplan-cn")
	expires := time.Now().Add(5 * time.Minute).UTC()
	var handed string
	previous := minimaxLogin
	minimaxLogin = func(ctx context.Context, home, provider string, out io.Writer, openBrowser func(string) error,
		onStart func(minimax.LoginInfo), onStage func(minimax.LoginStage)) (minimax.Credentials, error) {
		handed = provider
		if openBrowser == nil {
			return minimax.Credentials{}, errors.New("the flow was handed a browser opener")
		}
		onStart(minimax.LoginInfo{VerificationURL: "https://account.minimax.cn/oauth-authorize?user_code=X", UserCode: "X", ExpiresAt: expires})
		return minimax.Credentials{AccessToken: "token"}, nil
	}
	t.Cleanup(func() { minimaxLogin = previous })

	login, err := entry.Start(context.Background(), Env{Home: "/home"}, FlowDeviceCode)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return login.AuthorizeURL() != "" && login.UserCode() == "X" }, 5*time.Second, time.Millisecond)
	info := login.(interface{ DeviceCodeInfo() DeviceCodeInfo }).DeviceCodeInfo()
	require.True(t, info.ExpiresAt.Equal(expires), "the code's deadline must ride the snapshot")
	require.NoError(t, login.Wait(context.Background()))
	require.Equal(t, "minimax-mplan-cn", handed, "the flow must run for this sign-in's provider")
}

func TestMiniMaxOffersNameTheirOwnEndpoint(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode")
	stubMiniMax(t, stubMiniMaxAPI{
		creds:  minimax.Credentials{AccessToken: "a"},
		models: []minimax.ModelInfo{{ID: "MiniMax-M3.1-Flash", Name: "M3.1 Flash"}, {ID: "MiniMax-M3"}},
	})

	offers, err := entry.Offers(context.Background(), Env{Home: "/home"})
	require.NoError(t, err)
	require.Len(t, offers, 2)
	require.Equal(t, "MiniMax-M3.1-Flash", offers[0].Model)
	require.Equal(t, "M3.1 Flash", offers[0].Name)
	require.True(t, offers[0].Default, "the agent client's first-run model is the default")
	require.Equal(t, "minimax-mcode", offers[0].Provider)
	require.Equal(t, minimax.InferenceBase(minimax.IdentityCode, minimax.RegionGlobal), offers[0].BaseURL)
	require.Equal(t, minimaxCatalogProvider, offers[0].CatalogProvider,
		"a surface asks the catalog about the entry the row will read")
	require.False(t, offers[0].FromStaticList)
}

// A listing the vendor will not answer still shows the plan the account paid
// for, marked as the client's own static list so the page can say so.
func TestMiniMaxOffersFallBackToTheStaticList(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mplan")
	stubMiniMax(t, stubMiniMaxAPI{creds: minimax.Credentials{AccessToken: "a"}, modelsErr: errors.New("404")})

	offers, err := entry.Offers(context.Background(), Env{Home: "/home"})
	require.NoError(t, err)
	require.Len(t, offers, len(minimax.FallbackModelIDs))
	models := make([]string, 0, len(offers))
	for _, offer := range offers {
		require.True(t, offer.FromStaticList)
		require.Equal(t, minimax.InferenceBase(minimax.IdentityPlan, minimax.RegionGlobal), offer.BaseURL)
		models = append(models, offer.Model)
	}
	require.Contains(t, models, "MiniMax-M4", "the client's first-run catalog ships M4 too")
}

func TestMiniMaxOffersRefuseWithoutALogin(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode-cn")
	stubMiniMax(t, stubMiniMaxAPI{loginErr: errors.New("no login")})
	if _, err := entry.Offers(context.Background(), Env{Home: "/home"}); err == nil {
		t.Fatal("offers without a login must fail")
	}
}

func TestMiniMaxOffersCarryTheLiveSnapshotOrderAndNames(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode-cn")
	stubMiniMax(t, stubMiniMaxAPI{
		creds: minimax.Credentials{AccessToken: "a"},
		models: []minimax.ModelInfo{
			{ID: "MiniMax-M4", Name: "M4", ContextWindow: 1000000},
			{ID: "DeepSeek-Flash", Name: "DeepSeek-Flash-1214", ContextWindow: 1000000},
			{ID: "MiniMax-M3.1-Flash", Name: "M3.1-Flash", ContextWindow: 1000000},
			{ID: "MiniMax-M3", Name: "M3", ContextWindow: 1000000},
		},
	})

	offers, err := entry.Offers(context.Background(), Env{Home: "/home"})
	require.NoError(t, err)
	require.Len(t, offers, 4)
	require.Equal(t, "MiniMax-M4", offers[0].Model)
	require.Equal(t, "DeepSeek-Flash", offers[1].Model)
	require.Equal(t, "DeepSeek-Flash-1214", offers[1].Name)
	require.Equal(t, int64(1000000), offers[1].ContextWindow,
		"the snapshot's range maximum rides the offer")
	require.True(t, offers[2].Default, "the first-run default stays preselected")
	require.False(t, offers[0].FromStaticList)
}

func TestMiniMaxLiveOfferWritesItsContextWindowAsARowCap(t *testing.T) {
	ctx := context.Background()
	entry := minimaxEntry(t, "minimax-mcode-cn")
	stubMiniMax(t, stubMiniMaxAPI{
		creds:  minimax.Credentials{AccessToken: "a"},
		models: []minimax.ModelInfo{{ID: "DeepSeek-Flash", Name: "DeepSeek-Flash-1214", ContextWindow: 1000000}},
	})
	offers, err := entry.Offers(ctx, Env{Home: "/home"})
	require.NoError(t, err)
	require.Len(t, offers, 1)

	env := testEnv(t)
	ids, err := entry.Provision(ctx, env, offers, ProvisionOptions{})
	require.NoError(t, err)
	require.Len(t, ids, 1)
	row, err := (&state.LLMModelStore{DB: env.DB}).Get(ctx, ids[0])
	require.NoError(t, err)
	require.NotNil(t, row.CapContextWindow)
	require.EqualValues(t, 1000000, *row.CapContextWindow)
}

func TestMiniMaxProvisionWritesKeylessRowsUnderThePlan(t *testing.T) {
	env := testEnv(t)
	entry := minimaxEntry(t, "minimax-mplan-cn")
	base := minimax.InferenceBase(minimax.IdentityPlan, minimax.RegionCN)
	offers := []Offer{
		// A request body naming another host and another provider is not this
		// subscription's row to write: both are replaced.
		{Provider: "somewhere-else", Model: "MiniMax-M3.1-Flash", BaseURL: "https://example.invalid", Default: true},
		{Provider: "minimax-mplan-cn", Model: "MiniMax-M3"},
	}

	ids, err := entry.Provision(context.Background(), env, offers, ProvisionOptions{})
	require.NoError(t, err)
	require.Len(t, ids, 2)

	store := &state.LLMModelStore{DB: env.DB}
	for i, id := range ids {
		row, err := store.Get(context.Background(), id)
		require.NoError(t, err)
		require.Equal(t, "minimax-mplan-cn", row.Provider)
		require.Equal(t, offers[i].Model, row.Model)
		require.Equal(t, base, row.BaseURL)
		require.Equal(t, "/v1/messages", row.APIPath)
		require.Empty(t, row.APIKey, "the login is the credential")
		require.Equal(t, "minimax-mplan-cn", row.Source)
		require.Equal(t, minimaxCatalogProvider, row.CatalogProvider,
			"the row reads its capabilities from the provider the catalog files them under")
	}
}

// The listing carries ids and display names only, so it characterizes no input
// modality: every offer declares no kind, and the row it writes says nothing
// about images. A row that answers "no images" is read by the image gate as the
// vendor refusing pictures, which turned away a multimodal model for a fact
// nobody had stated (owner report 2026-12-11).
func TestMiniMaxOffersDeclareNoInputModality(t *testing.T) {
	ctx := context.Background()
	entry := minimaxEntry(t, "minimax-mcode")
	stubMiniMax(t, stubMiniMaxAPI{
		creds:  minimax.Credentials{AccessToken: "a"},
		models: []minimax.ModelInfo{{ID: "MiniMax-M3.1-Flash"}, {ID: "MiniMax-M3"}},
	})

	offers, err := entry.Offers(ctx, Env{Home: "/home"})
	require.NoError(t, err)
	require.Len(t, offers, 2)
	for _, offer := range offers {
		require.Empty(t, offer.Modalities, "%s: the listing says nothing about input modalities", offer.Model)
	}

	env := testEnv(t)
	ids, err := entry.Provision(ctx, env, offers, ProvisionOptions{})
	require.NoError(t, err)
	require.Len(t, ids, 2)
	store := &state.LLMModelStore{DB: env.DB}
	for _, id := range ids {
		row, err := store.Get(ctx, id)
		require.NoError(t, err)
		require.Nil(t, row.CapImages, "%s: the row must leave the image switch to the catalog", row.Model)
	}
}

func TestMiniMaxProvisionRefusesAnEmptyChoice(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode")
	if _, err := entry.Provision(context.Background(), testEnv(t), nil, ProvisionOptions{}); err == nil {
		t.Fatal("an empty choice must not write anything")
	}
}

// The account is the name the login carries: the token's claim, or the name the
// account API gave once and the login kept.
func TestMiniMaxAccountNamesTheLogin(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode")
	env := Env{Home: "/home"}
	previous := minimaxAccountName
	stubName := func(name string, err error) {
		minimaxAccountName = func(context.Context, string, string) (string, error) { return name, err }
	}
	t.Cleanup(func() { minimaxAccountName = previous })

	stubName("someone@example.com", nil)
	account, ok, err := entry.Account(context.Background(), env)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "someone@example.com", account.Name)

	stubName("", nil)
	_, ok, err = entry.Account(context.Background(), env)
	require.NoError(t, err)
	require.False(t, ok, "a login that names nobody reads as no account")

	stubName("", errors.New("the account API is unreachable"))
	_, ok, err = entry.Account(context.Background(), env)
	require.NoError(t, err)
	require.False(t, ok, "a name that cannot be read is no account, not a failed page")
}

// A listing the vendor refuses is about the login, not the network: the page
// says so instead of offering the static list a login could never call.
func TestMiniMaxOffersRefusesALoginTheVendorRefuses(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode")

	refused := &minimax.ModelsError{StatusCode: 401, Message: "invalid access token"}
	stubMiniMax(t, stubMiniMaxAPI{creds: minimax.Credentials{AccessToken: "a"}, modelsErr: refused})
	_, err := entry.Offers(context.Background(), Env{Home: "/home"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid access token")

	stubMiniMax(t, stubMiniMaxAPI{creds: minimax.Credentials{AccessToken: "a"}, modelsErr: &minimax.RedirectError{}})
	_, err = entry.Offers(context.Background(), Env{Home: "/home"})
	require.Error(t, err, "a request the vendor bounces to another host must not answer with a static list")

	// A listing that could not be read still answers with the models the
	// official client ships, marked as static.
	stubMiniMax(t, stubMiniMaxAPI{creds: minimax.Credentials{AccessToken: "a"}, modelsErr: errors.New("dial tcp: i/o timeout")})
	offers, err := entry.Offers(context.Background(), Env{Home: "/home"})
	require.NoError(t, err)
	require.NotEmpty(t, offers)
	require.True(t, offers[0].FromStaticList)
	require.Equal(t, "MiniMax-M3.1-Flash", offers[0].Model)
}

func TestMiniMaxLogoutClearsTheLoginAndRevokesBestEffort(t *testing.T) {
	env := Env{Home: t.TempDir()}
	provider := "minimax-mcode"
	stored := minimax.Credentials{
		AccessToken: "a", RefreshToken: "refresh-1",
		ExpiresAt: time.Now().Add(time.Hour), Identity: minimax.IdentityCode, Region: minimax.RegionGlobal,
	}
	raw, err := json.Marshal(stored)
	require.NoError(t, err)
	require.NoError(t, minimax.Save(minimax.DefaultPath(env.Home, provider), stored))
	require.NotEmpty(t, raw)

	revoked := ""
	previous := minimaxRevoke
	minimaxRevoke = func(ctx context.Context, ident minimax.Identity, region minimax.Region, refreshToken string) error {
		revoked = string(ident) + "/" + string(region) + "/" + refreshToken
		return errors.New("the account server is unreachable")
	}
	t.Cleanup(func() { minimaxRevoke = previous })

	// A refused revoke is not a failed sign-out: the local login is what was
	// asked for, and being offline must not keep it alive.
	require.NoError(t, minimaxEntry(t, provider).Logout(context.Background(), env))
	require.Equal(t, "mcode/global/refresh-1", revoked)

	var readBack minimax.Credentials
	_, err = minimax.LoadProcessCredentials(context.Background(), env.Home, provider)
	require.Error(t, err)
	require.Empty(t, readBack.AccessToken)
}

func TestMiniMaxUsageReportsThePlanMeter(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mplan")
	percent := 58
	stubMiniMax(t, stubMiniMaxAPI{
		creds: minimax.Credentials{AccessToken: "a"},
		usage: minimax.Usage{Model: "MiniMax-M3", Windows: []minimax.UsageWindow{
			{Kind: minimax.UsageInterval, RemainingPercent: &percent},
			{Kind: minimax.UsageWeekly, Unlimited: true},
		}},
	})

	usage, found, err := entry.Usage(context.Background(), Env{Home: "/home"})
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "MiniMax-M3", usage.Model)
	require.Len(t, usage.Windows, 2)
	require.Equal(t, UsageInterval, usage.Windows[0].Kind)
	require.Equal(t, 58, *usage.Windows[0].RemainingPercent)
	require.Equal(t, UsageWeekly, usage.Windows[1].Kind)
	require.True(t, usage.Windows[1].Unlimited)
}

func TestMiniMaxUsageWithoutALoginIsNoMeter(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode")
	stubMiniMax(t, stubMiniMaxAPI{loginErr: errors.New("no login")})
	_, found, err := entry.Usage(context.Background(), Env{Home: "/home"})
	require.NoError(t, err)
	require.False(t, found)
}

func TestMiniMaxUsageReportsAVendorsRefusal(t *testing.T) {
	entry := minimaxEntry(t, "minimax-mcode")
	stubMiniMax(t, stubMiniMaxAPI{creds: minimax.Credentials{AccessToken: "a"}, usageErr: errors.New("401")})
	_, found, err := entry.Usage(context.Background(), Env{Home: "/home"})
	require.Error(t, err)
	require.True(t, found)
}

func TestMiniMaxRefreshKeyHasNothingToRefresh(t *testing.T) {
	require.ErrorIs(t, minimaxEntry(t, "minimax-mcode").RefreshKey(context.Background(), Env{}, "row"), ErrNoKeyToRefresh)
}
