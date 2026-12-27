package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/application/service"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	appHttp "github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubNewsProv struct {
	name    model.NewsProvider
	enabled bool
	fn      func(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error)
}

func (s *stubNewsProv) Name() model.NewsProvider { return s.name }
func (s *stubNewsProv) Enabled() bool            { return s.enabled }
func (s *stubNewsProv) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if s.fn != nil {
		return s.fn(ctx, req)
	}
	return nil, nil
}

func TestNewsHandler_SearchAndPortfolio(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 30, 0, 0, time.UTC)
	updated := now.Add(5 * time.Minute)
	preview := "Shares rose sharply after earnings."
	userId := model.NewUserId(uuid.New())

	hRepo := newMockHoldingRepo()
	qty := decimal.NewFromInt(10)
	hid := model.NewHoldingId()
	hRepo.holdings[hid.String()] = model.Holding{
		Id:          hid,
		UserId:      userId,
		Name:        "Apple CEDEAR",
		Value:       model.MustMoneyFromFloat(2500),
		PricingMode: model.PricingModeMarket,
		Quantity:    &qty,
		Instrument:  &model.Instrument{Kind: model.AssetKindCEDEAR, Symbol: "AAPL", QuoteCurrency: model.CurrencyARS, PricingUnit: 1},
		CreatedAt:   now,
	}

	google := &stubNewsProv{
		name:    model.NewsProviderGoogleNews,
		enabled: true,
		fn: func(_ context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
			return []model.NewsArticle{
				{
					Title:          "Google headline for " + req.Query,
					SourceName:     "Reuters",
					URL:            "https://reuters.com/" + req.Query,
					PublishedAt:    now.Add(-30 * time.Minute),
					Provider:       model.NewsProviderGoogleNews,
					UpdatedAt:      nil,
					ContentPreview: nil,
				},
			}, nil
		},
	}
	guardian := &stubNewsProv{
		name:    model.NewsProviderGuardian,
		enabled: true,
		fn: func(_ context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
			return []model.NewsArticle{
				{
					Title:          "Guardian report for " + req.Query,
					SourceName:     "The Guardian",
					URL:            "https://theguardian.com/" + req.Query,
					PublishedAt:    now.Add(-5 * time.Minute),
					UpdatedAt:      &updated,
					Provider:       model.NewsProviderGuardian,
					ContentPreview: &preview,
				},
			}, nil
		},
	}

	newsSvc := service.NewNewsService([]outbound.NewsProvider{google, guardian}, hRepo, nil, func() time.Time { return now })
	r := appHttp.NewRouter(appHttp.RouterParams{
		JWTValidator:  &dummyJWTValidator{userId: userId},
		HealthHandler: appHttp.NewHealthHandler(),
		NewsHandler:   appHttp.NewNewsHandler(newsSvc),
	})

	// 1. Search endpoint returns exact normalized schema (including explicit nulls!)
	rec := do(t, r, "GET", "/api/v1/news?q=Bitcoin&limit=10&providers=google_news,guardian", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var raw struct {
		Articles []map[string]any `json:"articles"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	require.Len(t, raw.Articles, 2)

	// Newest first: Guardian (t-5m) then Google News (t-30m)
	assert.Equal(t, "guardian", raw.Articles[0]["provider"])
	assert.Equal(t, updated.Format(time.RFC3339), raw.Articles[0]["updated_at"])
	assert.Equal(t, preview, raw.Articles[0]["content_preview"])

	assert.Equal(t, "google_news", raw.Articles[1]["provider"])
	_, hasUpdated := raw.Articles[1]["updated_at"]
	_, hasPreview := raw.Articles[1]["content_preview"]
	assert.True(t, hasUpdated, "updated_at key must always be serialized (as null when absent)")
	assert.True(t, hasPreview, "content_preview key must always be serialized (as null when absent)")
	assert.Nil(t, raw.Articles[1]["updated_at"])
	assert.Nil(t, raw.Articles[1]["content_preview"])
	assert.Len(t, raw.Articles[1], 7) // exact normalized 7-field contract

	// 2. Validation errors
	rec = do(t, r, "GET", "/api/v1/news?limit=abc&providers=unknown", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	prob := decode[middleware.ProblemDetail](t, rec)
	assert.Len(t, prob.Errors, 3)

	// 3. Portfolio endpoint defaults to google_news only
	rec = do(t, r, "GET", "/api/v1/news/portfolio?limit=5&maxAssets=3", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	pResp := decode[dto.NewsResponse](t, rec)
	require.Len(t, pResp.Queries, 1)
	assert.Equal(t, "Apple stock", pResp.Queries[0].Query)
	assert.Equal(t, "CEDEAR:AAPL", pResp.Queries[0].InstrumentKey)
	require.Len(t, pResp.Articles, 1)
	require.Len(t, pResp.Providers, 1)
	assert.Equal(t, "google_news", pResp.Providers[0].Provider)

	// 4. Passing providers=all expands to all configured sources
	rec = do(t, r, "GET", "/api/v1/news/portfolio?limit=5&maxAssets=3&providers=all", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	pAll := decode[dto.NewsResponse](t, rec)
	require.Len(t, pAll.Articles, 2)
	require.Len(t, pAll.Providers, 2)
}
