package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	mcpAdapter "github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/mcp"
	"github.com/google/uuid"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubNewsUseCase struct {
	res inbound.NewsResult
}

func (s *stubNewsUseCase) SearchNews(_ context.Context, params inbound.NewsSearchParams) (inbound.NewsResult, error) {
	if params.Query == "" {
		return inbound.NewsResult{}, model.ErrInvalidNewsQuery
	}
	return s.res, nil
}

func (s *stubNewsUseCase) GetPortfolioNews(_ context.Context, _ inbound.PortfolioNewsParams) (inbound.NewsResult, error) {
	return s.res, nil
}

func TestMCPNewsTools(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	userId := model.NewUserId(uuid.New())
	preview := "Bitcoin traded higher on Monday."

	newsStub := &stubNewsUseCase{
		res: inbound.NewsResult{
			Articles: []model.NewsArticle{
				{
					Title:          "Bitcoin surges",
					SourceName:     "The Guardian",
					URL:            "https://theguardian.com/btc",
					PublishedAt:    now,
					Provider:       model.NewsProviderGuardian,
					ContentPreview: &preview,
				},
			},
			Queries: []model.AssetNewsQuery{{Query: "Bitcoin", HoldingName: "Bitcoin", InstrumentKey: "CRYPTO:BTC"}},
			Providers: []model.NewsProviderStatus{
				{Provider: model.NewsProviderGuardian, Status: model.NewsStatusOK, Count: 1},
			},
			FetchedAt: now,
		},
	}

	server := mcpAdapter.NewServer(mcpAdapter.Dependencies{
		Wealth:       &stubWealth{},
		Holdings:     &stubHoldings{},
		Debts:        &stubDebts{},
		Movements:    &stubMovements{},
		Platforms:    &stubPlatforms{},
		AssetClasses: &stubAssetClasses{},
		Snapshots:    &stubSnapshots{},
		Projections:  &stubProjections{},
		Preferences:  &stubPreferences{},
		News:         newsStub,
	})
	handler := mcpAdapter.AuthMiddleware(stubValidator{userId: userId}, "")(mcpAdapter.NewHTTPHandler(server))
	ts := httptest.NewServer(handler)
	defer ts.Close()

	ctx := context.Background()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-agent", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:             ts.URL,
		DisableStandaloneSSE: true,
		HTTPClient:           &http.Client{Transport: bearerRoundTripper{token: "valid-token"}},
	}, nil)
	require.NoError(t, err)
	defer session.Close()

	toolsRes, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, toolsRes.Tools, 26) // 24 core + 2 news tools (Market omitted here)
	byName := make(map[string]*sdkmcp.Tool, len(toolsRes.Tools))
	for _, tl := range toolsRes.Tools {
		byName[tl.Name] = tl
	}
	for _, name := range []string{"search_news", "get_portfolio_news"} {
		tl := byName[name]
		require.NotNil(t, tl, name)
		assert.True(t, tl.Annotations.ReadOnlyHint, name)
		assert.NotNil(t, tl.InputSchema, name)
		assert.NotNil(t, tl.OutputSchema, name)
		assert.Contains(t, tl.Description, "ONLY when the user explicitly asks", name)
	}

	searchRes, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "search_news",
		Arguments: map[string]any{"query": "Bitcoin", "limit": 5},
	})
	require.NoError(t, err)
	assert.False(t, searchRes.IsError)
	structured := searchRes.StructuredContent.(map[string]any)
	articles := structured["articles"].([]any)
	require.Len(t, articles, 1)
	assert.Equal(t, "Bitcoin surges", articles[0].(map[string]any)["title"])

	portRes, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_portfolio_news",
		Arguments: map[string]any{"maxAssets": 3},
	})
	require.NoError(t, err)
	assert.False(t, portRes.IsError)
}
