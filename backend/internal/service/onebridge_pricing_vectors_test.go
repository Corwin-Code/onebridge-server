//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// OneBridge pricing vectors.
//
// Each case takes one usage object as the upstream reports it, runs it through
// the gateway's own usage parser and RecordUsage, and compares the usage log
// with three amounts written in the vector file:
//
//	list    total_cost, the amount before any multiplier
//	charge  actual_cost, what the user pays; the balance command carries it
//	        rounded to eight decimal places
//	cost    what the upstream account costs, by the dashboard formula
//	        COALESCE(account_stats_cost, total_cost) * account_rate_multiplier
//
// Prices in the file are per million tokens, as an operator types them into
// the channel form, and are converted the way the form converts them.
//
// Every case runs once per entry of "catalogs": "bundled" loads the price file
// shipped in this repository, "none" leaves only the hardcoded fallback
// prices. A channel whose amounts are the same under both does not depend on
// the price table, which production refreshes from a remote source.
//
// The committed file holds sample multipliers. The real table stays outside
// Git; point ONEBRIDGE_PRICING_VECTORS at it to check it the same way.
const (
	oneBridgePricingVectorsEnv     = "ONEBRIDGE_PRICING_VECTORS"
	oneBridgePricingVectorsSample  = "testdata/onebridge_pricing_vectors.json"
	oneBridgePricingVectorsCatalog = "../../resources/model-pricing/model_prices_and_context_window.json"
	oneBridgePricingVectorsDelta   = 1e-9
)

type oneBridgePricingVectors struct {
	Note     string                    `json:"note"`
	Catalogs []string                  `json:"catalogs"`
	Channels []oneBridgeVectorChannel  `json:"channels"`
	Groups   []oneBridgeVectorGroup    `json:"groups"`
	Accounts []oneBridgeVectorAccount  `json:"accounts"`
	Cases    []oneBridgeVectorCase     `json:"cases"`
	Unlisted []oneBridgeVectorUnlisted `json:"unlisted"`
}

type oneBridgeVectorPrices struct {
	Input         *float64 `json:"input"`
	Output        *float64 `json:"output"`
	CacheWrite    *float64 `json:"cache_write"`
	CacheWrite1h  *float64 `json:"cache_write_1h"`
	CacheWrite12h *float64 `json:"cache_write_12h"`
	CacheRead     *float64 `json:"cache_read"`
}

type oneBridgeVectorInterval struct {
	MinTokens int  `json:"min_tokens"`
	MaxTokens *int `json:"max_tokens"`
	oneBridgeVectorPrices
}

type oneBridgeVectorPricing struct {
	Models []string `json:"models"`
	oneBridgeVectorPrices
	Intervals   []oneBridgeVectorInterval `json:"intervals"`
	TimePricing *ChannelTimePricing       `json:"time_pricing"`
}

type oneBridgeVectorChannel struct {
	Name                       string                   `json:"name"`
	Platform                   string                   `json:"platform"`
	Groups                     []string                 `json:"groups"`
	RestrictModels             bool                     `json:"restrict_models"`
	ApplyPricingToAccountStats bool                     `json:"apply_pricing_to_account_stats"`
	ModelPricing               []oneBridgeVectorPricing `json:"model_pricing"`
}

type oneBridgeVectorGroup struct {
	Name                      string  `json:"name"`
	Platform                  string  `json:"platform"`
	RateMultiplier            float64 `json:"rate_multiplier"`
	LongContextPricingEnabled bool    `json:"long_context_pricing_enabled"`
}

type oneBridgeVectorAccount struct {
	Name           string         `json:"name"`
	Platform       string         `json:"platform"`
	Type           string         `json:"type"`
	RateMultiplier float64        `json:"rate_multiplier"`
	Extra          map[string]any `json:"extra"`
}

// oneBridgeVectorCase is one priced request. Gateway picks the code path:
// "messages" is GatewayService with the Anthropic usage shape, "responses" is
// OpenAIGatewayService with the OpenAI usage shape.
type oneBridgeVectorCase struct {
	Name    string          `json:"name"`
	Gateway string          `json:"gateway"`
	Group   string          `json:"group"`
	Account string          `json:"account"`
	Model   string          `json:"model"`
	At      time.Time       `json:"at"`
	Usage   json.RawMessage `json:"usage"`
	List    *float64        `json:"list"`
	Charge  *float64        `json:"charge"`
	Cost    *float64        `json:"cost"`
}

// oneBridgeVectorUnlisted names a model the group's channel must refuse.
type oneBridgeVectorUnlisted struct {
	Group string `json:"group"`
	Model string `json:"model"`
}

type oneBridgeVectorChannelRepo struct {
	ChannelRepository
	channels  []Channel
	platforms map[int64]string
}

func (r *oneBridgeVectorChannelRepo) ListAll(context.Context) ([]Channel, error) {
	return r.channels, nil
}

func (r *oneBridgeVectorChannelRepo) GetGroupPlatforms(context.Context, []int64) (map[int64]string, error) {
	return r.platforms, nil
}

type oneBridgePricingEnv struct {
	billing  *BillingService
	channels *ChannelService
	resolver *ModelPricingResolver
	groups   map[string]*Group
	accounts map[string]*Account
}

func TestOneBridgePricingVectors(t *testing.T) {
	path := os.Getenv(oneBridgePricingVectorsEnv)
	if path == "" {
		path = filepath.FromSlash(oneBridgePricingVectorsSample)
	}
	vectors := loadOneBridgePricingVectors(t, path)
	require.NotEmpty(t, vectors.Catalogs, "catalogs")
	require.NotEmpty(t, vectors.Cases, "cases")

	for _, catalog := range vectors.Catalogs {
		t.Run("catalog="+catalog, func(t *testing.T) {
			env := newOneBridgePricingEnv(t, vectors, catalog)
			for _, c := range vectors.Cases {
				t.Run(c.Name, func(t *testing.T) { env.checkCase(t, c) })
			}
			for _, u := range vectors.Unlisted {
				t.Run("unlisted "+u.Group+" "+u.Model, func(t *testing.T) {
					group := env.groups[u.Group]
					require.NotNil(t, group, "group %q", u.Group)
					require.True(t, env.channels.IsModelRestricted(context.Background(), group.ID, u.Model),
						"the channel accepts %q", u.Model)
				})
			}
		})
	}
}

func loadOneBridgePricingVectors(t *testing.T, path string) oneBridgePricingVectors {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	decoder := json.NewDecoder(bytes.NewReader(body))
	// A mistyped price key would otherwise read as "not set" and pass.
	decoder.DisallowUnknownFields()
	var vectors oneBridgePricingVectors
	require.NoError(t, decoder.Decode(&vectors), "vector file %s", filepath.Base(path))
	return vectors
}

func newOneBridgePricingEnv(t *testing.T, vectors oneBridgePricingVectors, catalog string) *oneBridgePricingEnv {
	t.Helper()
	var prices *PricingService
	switch catalog {
	case "bundled":
		body, err := os.ReadFile(filepath.FromSlash(oneBridgePricingVectorsCatalog))
		require.NoError(t, err)
		prices = newStubPricingServiceFromJSON(t, string(body))
	case "none":
	default:
		t.Fatalf("unknown catalog %q", catalog)
	}

	env := &oneBridgePricingEnv{
		billing:  NewBillingService(&config.Config{}, prices),
		groups:   make(map[string]*Group, len(vectors.Groups)),
		accounts: make(map[string]*Account, len(vectors.Accounts)),
	}
	platforms := make(map[int64]string, len(vectors.Groups))
	for i, g := range vectors.Groups {
		require.NotEmpty(t, g.Name, "group name")
		require.Nil(t, env.groups[g.Name], "group %q is listed twice", g.Name)
		group := &Group{
			ID:                        int64(i + 1),
			Name:                      g.Name,
			Platform:                  g.Platform,
			RateMultiplier:            g.RateMultiplier,
			Status:                    StatusActive,
			Hydrated:                  true,
			LongContextPricingEnabled: g.LongContextPricingEnabled,
		}
		env.groups[g.Name] = group
		platforms[group.ID] = g.Platform
	}
	for i, a := range vectors.Accounts {
		require.NotEmpty(t, a.Name, "account name")
		require.Nil(t, env.accounts[a.Name], "account %q is listed twice", a.Name)
		multiplier := a.RateMultiplier
		env.accounts[a.Name] = &Account{
			ID:             int64(i + 1),
			Name:           a.Name,
			Platform:       a.Platform,
			Type:           a.Type,
			RateMultiplier: &multiplier,
			Extra:          a.Extra,
		}
	}

	channels := make([]Channel, 0, len(vectors.Channels))
	for i, ch := range vectors.Channels {
		channel := Channel{
			ID:                         int64(i + 1),
			Name:                       ch.Name,
			Status:                     StatusActive,
			RestrictModels:             ch.RestrictModels,
			ApplyPricingToAccountStats: ch.ApplyPricingToAccountStats,
		}
		for _, name := range ch.Groups {
			group := env.groups[name]
			require.NotNil(t, group, "channel %q names unknown group %q", ch.Name, name)
			require.Equal(t, ch.Platform, group.Platform, "channel %q and group %q differ in platform", ch.Name, name)
			channel.GroupIDs = append(channel.GroupIDs, group.ID)
		}
		for _, p := range ch.ModelPricing {
			require.NotEmpty(t, p.Models, "channel %q has a price entry without models", ch.Name)
			entry := ChannelModelPricing{
				Platform:    ch.Platform,
				Models:      p.Models,
				BillingMode: BillingModeToken,
				TimePricing: p.TimePricing,
			}
			entry.InputPrice, entry.OutputPrice, entry.CacheWritePrice, entry.CacheWrite1hPrice, entry.CacheWrite12hPrice, entry.CacheReadPrice = p.perToken()
			for order, iv := range p.Intervals {
				interval := PricingInterval{MinTokens: iv.MinTokens, MaxTokens: iv.MaxTokens, SortOrder: order}
				interval.InputPrice, interval.OutputPrice, interval.CacheWritePrice, interval.CacheWrite1hPrice, interval.CacheWrite12hPrice, interval.CacheReadPrice = iv.perToken()
				entry.Intervals = append(entry.Intervals, interval)
			}
			channel.ModelPricing = append(channel.ModelPricing, entry)
		}
		channels = append(channels, channel)
	}

	env.channels = NewChannelService(&oneBridgeVectorChannelRepo{channels: channels, platforms: platforms}, nil, nil, nil, nil)
	env.resolver = NewModelPricingResolver(env.channels, env.billing)
	return env
}

// perToken converts per-million prices the way the channel form does
// (mTokToPerToken in frontend/src/components/admin/channel/types.ts): divide
// by a million and keep ten significant digits.
func (p oneBridgeVectorPrices) perToken() (input, output, cacheWrite, cacheWrite1h, cacheWrite12h, cacheRead *float64) {
	convert := func(perMillion *float64) *float64 {
		if perMillion == nil {
			return nil
		}
		value, err := strconv.ParseFloat(strconv.FormatFloat(*perMillion/1e6, 'e', 9, 64), 64)
		if err != nil {
			panic(err)
		}
		return &value
	}
	return convert(p.Input), convert(p.Output), convert(p.CacheWrite), convert(p.CacheWrite1h), convert(p.CacheWrite12h), convert(p.CacheRead)
}

func (e *oneBridgePricingEnv) checkCase(t *testing.T, c oneBridgeVectorCase) {
	t.Helper()
	group := e.groups[c.Group]
	require.NotNil(t, group, "group %q", c.Group)
	account := e.accounts[c.Account]
	require.NotNil(t, account, "account %q", c.Account)
	require.False(t, c.At.IsZero(), "at")
	require.NotNil(t, c.List, "list")
	require.NotNil(t, c.Charge, "charge")
	require.NotNil(t, c.Cost, "cost")
	require.True(t, json.Valid(c.Usage), "usage")

	ctx := context.Background()
	require.False(t, e.channels.IsModelRestricted(ctx, group.ID, c.Model), "the channel refuses %q", c.Model)

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{}
	apiKey := &APIKey{ID: 1, GroupID: &group.ID, Group: group}
	user := &User{ID: 1}
	body := []byte(`{"usage":` + string(c.Usage) + `}`)

	switch c.Gateway {
	case "messages":
		svc := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		svc.billingService, svc.channelService, svc.resolver = e.billing, e.channels, e.resolver
		require.NoError(t, svc.RecordUsage(ctx, &RecordUsageInput{
			Result:    &ForwardResult{RequestID: "onebridge-vector", Usage: *parseClaudeUsageFromResponseBody(body), Model: c.Model, Duration: time.Second},
			APIKey:    apiKey,
			User:      user,
			Account:   account,
			PricingAt: c.At,
		}))
	case "responses":
		usage, ok := extractOpenAIUsageFromJSONBytes(body)
		require.True(t, ok, "usage is not an OpenAI usage object")
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.usageBillingRepo = billingRepo
		svc.billingService, svc.channelService, svc.resolver = e.billing, e.channels, e.resolver
		require.NoError(t, svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
			Result:    &OpenAIForwardResult{RequestID: "onebridge-vector", Usage: usage, Model: c.Model, Duration: time.Second},
			APIKey:    apiKey,
			User:      user,
			Account:   account,
			PricingAt: c.At,
		}))
	default:
		t.Fatalf("unknown gateway %q", c.Gateway)
	}

	log := usageRepo.lastLog
	require.NotNil(t, log, "no usage log was written")
	require.NotNil(t, log.AccountRateMultiplier, "the usage log has no account multiplier")
	require.NotNil(t, billingRepo.lastCmd, "no billing command was sent")

	// usage_log_repo_dashboard.go computes the account-side cost this way.
	cost := log.TotalCost
	if log.AccountStatsCost != nil {
		cost = *log.AccountStatsCost
	}
	cost *= *log.AccountRateMultiplier

	var wrong []string
	within := func(name string, want, got, delta float64) {
		if diff := want - got; diff > delta || diff < -delta {
			wrong = append(wrong, fmt.Sprintf("%s: file %.9f, computed %.9f", name, want, got))
		}
	}
	compare := func(name string, want, got float64) { within(name, want, got, oneBridgePricingVectorsDelta) }
	compare("list", *c.List, log.TotalCost)
	compare("charge", *c.Charge, log.ActualCost)
	// The balance moves by the charge rounded to UsageBillingMonetaryScale
	// places, so it may sit up to half a unit of the last place away.
	within("charge sent to billing", *c.Charge, billingRepo.lastCmd.BalanceCost, oneBridgePricingVectorsDelta+0.5e-8)
	compare("cost", *c.Cost, cost)
	compare("group multiplier on the usage log", group.RateMultiplier, log.RateMultiplier)
	compare("account multiplier on the usage log", account.BillingRateMultiplier(), *log.AccountRateMultiplier)
	if len(wrong) > 0 {
		t.Fatal(strings.Join(wrong, "\n"))
	}
}
