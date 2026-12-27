package service_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/service"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubRateLimitErr struct {
	msg        string
	retryAfter time.Duration
}

func (e stubRateLimitErr) Error() string                       { return e.msg }
func (e stubRateLimitErr) IsRateLimited() bool                 { return true }
func (e stubRateLimitErr) RetryAfterDuration() time.Duration   { return e.retryAfter }

type stubNewsProvider struct {
	name     model.NewsProvider
	enabled  bool
	combine  bool
	fn       func(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error)
	calls    atomic.Int32
	lastQ    atomic.Value
}

func (p *stubNewsProvider) Name() model.NewsProvider { return p.name }
func (p *stubNewsProvider) Enabled() bool            { return p.enabled }
func (p *stubNewsProvider) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	p.calls.Add(1)
	p.lastQ.Store(req.Query)
	if p.fn != nil {
		return p.fn(ctx, req)
	}
	return nil, nil
}

type stubCombinedNewsProvider struct {
	stubNewsProvider
}

func (p *stubCombinedNewsProvider) CombineQueries(queries []string) string {
	out := "("
	for i, q := range queries {
		if i > 0 {
			out += " OR "
		}
		out += q
	}
	return out + ")"
}

func TestNewsService_PartialFailureRateLimitAndDedupe(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	google := &stubNewsProvider{
		name:    model.NewsProviderGoogleNews,
		enabled: true,
		fn: func(_ context.Context, _ outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
			return []model.NewsArticle{
				{
					Title:       "Bitcoin jumps on ETF inflow surge",
					SourceName:  "Reuters",
					URL:         "https://reuters.com/btc-etf",
					PublishedAt: now.Add(-10 * time.Minute),
					Provider:    model.NewsProviderGoogleNews,
				},
			}, nil
		},
	}
	gdelt := &stubNewsProvider{
		name:    model.NewsProviderGDELT,
		enabled: true,
		fn: func(_ context.Context, _ outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
			return nil, stubRateLimitErr{msg: "gdelt: HTTP 429", retryAfter: 45 * time.Second}
		},
	}
	guardian := &stubNewsProvider{
		name:    model.NewsProviderGuardian,
		enabled: false, // GUARDIAN_API_KEY not set
	}

	svc := service.NewNewsService(
		[]outbound.NewsProvider{google, gdelt, guardian},
		nil,
		nil,
		clock,
		service.NewsServiceConfig{CacheTTL: 5 * time.Minute, DegradedCacheTTL: time.Minute},
	)

	// Default (empty Providers) queries ONLY google_news.
	defRes, err := svc.SearchNews(context.Background(), inbound.NewsSearchParams{Query: "Solana", Limit: 10})
	require.NoError(t, err)
	require.Len(t, defRes.Providers, 1)
	assert.Equal(t, model.NewsProviderGoogleNews, defRes.Providers[0].Provider)
	assert.Equal(t, int32(0), gdelt.calls.Load())

	// Passing "all" expands across every configured provider.
	res, err := svc.SearchNews(context.Background(), inbound.NewsSearchParams{Query: "Bitcoin", Limit: 10, Providers: []model.NewsProvider{model.NewsProviderAll}})
	require.NoError(t, err)
	require.Len(t, res.Articles, 1)
	assert.Equal(t, "Bitcoin jumps on ETF inflow surge", res.Articles[0].Title)
	require.Len(t, res.Providers, 3)
	assert.Equal(t, model.NewsStatusOK, res.Providers[0].Status)
	assert.Equal(t, model.NewsStatusRateLimited, res.Providers[1].Status)
	assert.Equal(t, model.NewsStatusSkipped, res.Providers[2].Status)

	// Second query with different term hits GDELT cooldown and does NOT call GDELT again.
	res2, err := svc.SearchNews(context.Background(), inbound.NewsSearchParams{Query: "Ethereum", Limit: 10, Providers: []model.NewsProvider{model.NewsProviderAll}})
	require.NoError(t, err)
	assert.Len(t, res2.Articles, 1)
	assert.Equal(t, int32(1), gdelt.calls.Load())
	assert.Equal(t, model.NewsStatusRateLimited, res2.Providers[1].Status)

	// Same query hits L1 cache and doesn't re-call Google News.
	_, err = svc.SearchNews(context.Background(), inbound.NewsSearchParams{Query: "Bitcoin", Limit: 10, Providers: []model.NewsProvider{model.NewsProviderAll}})
	require.NoError(t, err)
	assert.Equal(t, int32(3), google.calls.Load())
}

func TestNewsService_TotalOutageNotCachedAndPanicContained(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	panicker := &stubNewsProvider{
		name:    model.NewsProviderGoogleNews,
		enabled: true,
		fn: func(_ context.Context, _ outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
			panic("boom")
		},
	}
	failer := &stubNewsProvider{
		name:    model.NewsProviderGDELT,
		enabled: true,
		fn: func(_ context.Context, _ outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
			return nil, errors.New("network error")
		},
	}

	svc := service.NewNewsService([]outbound.NewsProvider{panicker, failer}, nil, nil, func() time.Time { return now })
	res, err := svc.SearchNews(context.Background(), inbound.NewsSearchParams{Query: "NVDA", Providers: []model.NewsProvider{model.NewsProviderAll}})
	require.NoError(t, err)
	assert.Empty(t, res.Articles)
	assert.Equal(t, model.NewsStatusError, res.Providers[0].Status)
	assert.Contains(t, res.Providers[0].Error, "panic")
	assert.Equal(t, model.NewsStatusError, res.Providers[1].Status)

	// Retries immediately instead of serving cached total outage.
	_, err = svc.SearchNews(context.Background(), inbound.NewsSearchParams{Query: "NVDA", Providers: []model.NewsProvider{model.NewsProviderAll}})
	require.NoError(t, err)
	assert.Equal(t, int32(2), failer.calls.Load())
}

func TestNewsService_GetPortfolioNews_CombinesForGDELTAndHandlesEmptyHoldings(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	userId := model.NewUserId(uuid.New())
	emptyUser := model.NewUserId(uuid.New())
	hRepo := newMockHoldingRepo()

	qty := decimal.NewFromInt(1)
	btcID := model.NewHoldingId()
	hRepo.holdings[btcID.String()] = model.Holding{
		Id:          btcID,
		UserId:      userId,
		Name:        "Bitcoin",
		Value:       model.MustMoneyFromFloat(5000),
		PricingMode: model.PricingModeMarket,
		Quantity:    &qty,
		Instrument:  &model.Instrument{Kind: model.AssetKindCrypto, Symbol: "BTC", QuoteCurrency: model.CurrencyUSD, PricingUnit: 1},
		CreatedAt:   now,
	}
	meliID := model.NewHoldingId()
	hRepo.holdings[meliID.String()] = model.Holding{
		Id:          meliID,
		UserId:      userId,
		Name:        "Mercado Libre",
		Value:       model.MustMoneyFromFloat(3000),
		PricingMode: model.PricingModeManual,
		CreatedAt:   now,
	}

	google := &stubNewsProvider{
		name:    model.NewsProviderGoogleNews,
		enabled: true,
		fn: func(_ context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
			return []model.NewsArticle{
				{Title: "Story for " + req.Query, SourceName: "News", URL: "https://example.com/" + req.Query, PublishedAt: now, Provider: model.NewsProviderGoogleNews},
			}, nil
		},
	}
	gdelt := &stubCombinedNewsProvider{
		stubNewsProvider: stubNewsProvider{
			name:    model.NewsProviderGDELT,
			enabled: true,
			fn: func(_ context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
				return []model.NewsArticle{
					{Title: "Combined portfolio story", SourceName: "reuters.com", URL: "https://reuters.com/portfolio", PublishedAt: now.Add(-time.Minute), Provider: model.NewsProviderGDELT},
				}, nil
			},
		},
	}

	svc := service.NewNewsService([]outbound.NewsProvider{google, gdelt}, hRepo, nil, func() time.Time { return now })

	// Empty portfolio makes zero upstream calls.
	emptyRes, err := svc.GetPortfolioNews(context.Background(), inbound.PortfolioNewsParams{UserId: emptyUser})
	require.NoError(t, err)
	assert.Empty(t, emptyRes.Articles)
	assert.Equal(t, int32(0), google.calls.Load())
	assert.Equal(t, int32(0), gdelt.calls.Load())

	res, err := svc.GetPortfolioNews(context.Background(), inbound.PortfolioNewsParams{
		UserId:    userId,
		Limit:     10,
		MaxAssets: 5,
		Providers: []model.NewsProvider{model.NewsProviderAll},
	})
	require.NoError(t, err)
	assert.Len(t, res.Queries, 2)
	assert.Len(t, res.Articles, 3)
	assert.Equal(t, int32(2), google.calls.Load()) // 1 per holding
	assert.Equal(t, int32(1), gdelt.calls.Load())  // combined OR query!
	assert.Equal(t, "(Bitcoin OR Mercado Libre)", gdelt.lastQ.Load())
}
