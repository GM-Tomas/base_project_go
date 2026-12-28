package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/app"
	"github.com/google/uuid"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type e2eNewsProvider struct {
	name    model.NewsProvider
	enabled bool
	fn      func(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error)
}

func (p *e2eNewsProvider) Name() model.NewsProvider { return p.name }
func (p *e2eNewsProvider) Enabled() bool            { return p.enabled }
func (p *e2eNewsProvider) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if p.fn != nil {
		return p.fn(ctx, req)
	}
	return nil, nil
}

func TestNewsEndpoints_EndToEndWithMongo(t *testing.T) {
	cfg := testConfig(t)
	cfg.MongoDBName = "test_news_" + uuid.NewString()[:8]
	cfg.DevUserID = uuid.NewString()

	now := time.Now().UTC().Truncate(time.Second)
	btcKey := model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: "BTC"}
	marketProv := &e2eMarketProvider{
		quotes: map[model.InstrumentKey]model.Quote{
			btcKey: {Key: btcKey, Price: decimal.NewFromInt(90000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now},
		},
		fx: model.FXRates{
			Mep:       &model.FXRateQuote{Buy: decimal.NewFromInt(1640), Sell: decimal.NewFromInt(1650), Mid: decimal.NewFromInt(1645), UpdatedAt: now, Source: "dolarapi"},
			UpdatedAt: now,
			Source:    "dolarapi",
		},
	}

	preview := "Institutional inflows lifted Bitcoin above key resistance."
	upd := now.Add(2 * time.Minute)
	newsProvs := []outbound.NewsProvider{
		&e2eNewsProvider{
			name:    model.NewsProviderGoogleNews,
			enabled: true,
			fn: func(_ context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
				return []model.NewsArticle{
					{
						Title:       "Market report on " + req.Query,
						SourceName:  "Reuters",
						URL:         "https://reuters.com/news/" + req.Query,
						PublishedAt: now.Add(-15 * time.Minute),
						Provider:    model.NewsProviderGoogleNews,
					},
				}, nil
			},
		},
		&e2eNewsProvider{
			name:    model.NewsProviderGuardian,
			enabled: true,
			fn: func(_ context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
				return []model.NewsArticle{
					{
						Title:          "Guardian brief on " + req.Query,
						SourceName:     "The Guardian",
						URL:            "https://theguardian.com/news/" + req.Query,
						PublishedAt:    now.Add(-5 * time.Minute),
						UpdatedAt:      &upd,
						Provider:       model.NewsProviderGuardian,
						ContentPreview: &preview,
					},
				}, nil
			},
		},
	}

	a, err := app.BuildAppWithProviders(context.Background(), cfg, marketProv, newsProvs)
	require.NoError(t, err)
	defer a.Cleanup()

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		a.Handler.ServeHTTP(rec, req)
		return rec
	}

	// Add one MARKET holding and one MANUAL holding
	for _, payload := range []map[string]any{
		{"name": "Bitcoin", "assetClass": "Crypto", "platform": "Binance", "pricingMode": "MARKET", "quantity": 0.2, "instrument": map[string]any{"kind": "CRYPTO", "symbol": "BTC"}},
		{"name": "Mercado Libre", "assetClass": "Equity", "platform": "IBKR", "valueUsd": 4000},
	} {
		rec := call("POST", "/api/v1/holdings", payload)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}

	// Portfolio news defaults to google_news (2 articles: 1 per holding)
	rec := call("GET", "/api/v1/news/portfolio?limit=10&maxAssets=5", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp dto.NewsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Queries, 2)
	assert.Equal(t, "Bitcoin", resp.Queries[0].Query)
	assert.Equal(t, "Mercado Libre", resp.Queries[1].Query)
	require.Len(t, resp.Articles, 2)
	assert.Equal(t, "google_news", resp.Articles[0].Provider)
	require.Len(t, resp.Providers, 1)

	// Passing providers=all expands to both google_news and guardian
	rec = call("GET", "/api/v1/news/portfolio?limit=10&maxAssets=5&providers=all", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Articles, 4)
	assert.Equal(t, "guardian", resp.Articles[0].Provider)
	assert.NotNil(t, resp.Articles[0].UpdatedAt)
	assert.NotNil(t, resp.Articles[0].ContentPreview)

	// Direct search endpoint with providers=all
	rec = call("GET", "/api/v1/news?q=YPF&limit=5&providers=all", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var searchResp dto.NewsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &searchResp))
	require.Len(t, searchResp.Articles, 2)
	assert.Nil(t, searchResp.Articles[1].UpdatedAt)
	assert.Nil(t, searchResp.Articles[1].ContentPreview)

	// End-to-end MCP client over /mcp: verify on-demand news instructions + tool catalog + live execution
	ts := httptest.NewServer(a.Handler)
	defer ts.Close()
	ctx := context.Background()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "news-test-agent", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		DisableStandaloneSSE: true,
		HTTPClient:           ts.Client(),
	}, nil)
	require.NoError(t, err)
	defer session.Close()

	assert.Contains(t, session.InitializeResult().Instructions, "News (on-demand only)")
	assert.Contains(t, session.InitializeResult().Instructions, "google_news")
	toolsRes, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, toolsRes.Tools, 29) // 24 core + 3 market + 2 news

	mcpPortRes, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_portfolio_news",
		Arguments: map[string]any{"limit": 10, "maxAssets": 5, "providers": []string{"all"}},
	})
	require.NoError(t, err)
	assert.False(t, mcpPortRes.IsError)
	structured := mcpPortRes.StructuredContent.(map[string]any)
	assert.Len(t, structured["articles"].([]any), 4)
	assert.Len(t, structured["queries"].([]any), 2)
}
