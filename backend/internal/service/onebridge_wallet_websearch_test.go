//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/websearch"
	"github.com/stretchr/testify/require"
)

// 网关自带的搜索代答不计用量。钱包付费的请求即使只带一个名叫 web_search 的工具，
// 也照常转给上游，由用户自己的工具或上游的工具来答。
func TestShouldEmulateWebSearch_NotForOneBridgeWallet(t *testing.T) {
	SetWebSearchManager(websearch.NewManager([]websearch.ProviderConfig{{Type: "brave", APIKey: "k"}}, nil))
	defer SetWebSearchManager(nil)
	setGlobalWebSearchConfig(&WebSearchEmulationConfig{
		Enabled:   true,
		Providers: []WebSearchProviderConfig{{Type: "brave", APIKey: "k"}},
	})
	defer clearGlobalWebSearchConfig()

	svc := &GatewayService{settingService: newSettingServiceForWebSearchTest(true)}
	account := newAnthropicAPIKeyAccount(WebSearchModeEnabled)
	named := []byte(`{"tools":[{"name":"web_search","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"test"}]}`)
	require.True(t, svc.shouldEmulateWebSearch(context.Background(), account, nil, named))
	require.True(t, svc.shouldEmulateWebSearch(context.Background(), account, nil, webSearchToolBody))

	wallet := WithOneBridgeWallet(context.Background(), 7, func(context.Context) (float64, error) { return 1, nil })
	require.False(t, svc.shouldEmulateWebSearch(wallet, account, nil, named))
	require.False(t, svc.shouldEmulateWebSearch(wallet, account, nil, webSearchToolBody))
	require.False(t, shouldEmulateWebSearchFor(wallet, svc.settingService, nil, account, nil, named))
}
