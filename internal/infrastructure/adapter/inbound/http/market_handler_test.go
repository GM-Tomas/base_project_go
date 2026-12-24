package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/application/service"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	appHttp "github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubMarketProvider struct {
	quotes map[model.InstrumentKey]model.Quote
	fx     model.FXRates
	fxErr  error
}

func (s *stubMarketProvider) FetchQuotes(_ context.Context, keys []model.InstrumentKey) (map[model.InstrumentKey]model.Quote, error) {
	out := make(map[model.InstrumentKey]model.Quote)
	for _, k := range keys {
		if q, ok := s.quotes[k]; ok {
			out[k] = q
		}
	}
	return out, nil
}

func (s *stubMarketProvider) FetchFXRates(_ context.Context) (model.FXRates, error) {
	if s.fxErr != nil {
		return model.FXRates{}, s.fxErr
	}
	return s.fx, nil
}

func newMarketTestRouter(userId model.UserId, provider *stubMarketProvider) http.Handler {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	hRepo := newMockHoldingRepo()
	pRepo := newMockPlatformRepo(hRepo)
	mRepo := &mockMovementRepo{}
	qRepo := &mockQuotaRepo{counts: map[string]int{}}
	csRepo := newMockClassSettingsRepo()
	prefRepo := &mockPreferencesRepo{saved: map[model.UserId]model.Preferences{}}

	marketSvc := service.NewMarketDataService(provider, nil, hRepo, prefRepo, clock)
	holdingSvc := service.NewHoldingService(passthroughTx{}, hRepo, pRepo, csRepo, mRepo, qRepo, clock).WithValuator(marketSvc)

	return appHttp.NewRouter(appHttp.RouterParams{
		JWTValidator:       &dummyJWTValidator{userId: userId},
		HealthHandler:      appHttp.NewHealthHandler(),
		HoldingHandler:     appHttp.NewHoldingHandler(holdingSvc),
		PreferencesHandler: appHttp.NewPreferencesHandler(service.NewPreferencesService(prefRepo)),
		MarketHandler:      appHttp.NewMarketHandler(marketSvc),
	})
}

func TestMarketHandler_FXQuotesAndHoldingsFlow(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	userId := model.NewUserId(uuid.New())

	btcKey := model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: "BTC"}
	cedearKey := model.InstrumentKey{Kind: model.AssetKindCEDEAR, Symbol: "AAPL"}
	onKey := model.InstrumentKey{Kind: model.AssetKindArgON, Symbol: "AEC3D"}

	provider := &stubMarketProvider{
		quotes: map[model.InstrumentKey]model.Quote{
			btcKey:    {Key: btcKey, Price: decimal.NewFromInt(90000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now},
			cedearKey: {Key: cedearKey, Price: decimal.NewFromInt(17500), Currency: model.CurrencyARS, Source: "data912", QuotedAt: now},
			onKey:     {Key: onKey, Price: decimal.NewFromFloat(102.5), Currency: model.CurrencyUSD, Source: "data912", QuotedAt: now},
		},
		fx: model.FXRates{
			Blue:      &model.FXRateQuote{Buy: decimal.NewFromInt(1685), Sell: decimal.NewFromInt(1705), Mid: decimal.NewFromInt(1695), UpdatedAt: now, Source: "dolarapi"},
			Mep:       &model.FXRateQuote{Buy: decimal.NewFromInt(1640), Sell: decimal.NewFromInt(1650), Mid: decimal.NewFromInt(1645), UpdatedAt: now, Source: "dolarapi"},
			Ccl:       &model.FXRateQuote{Buy: decimal.NewFromInt(1740), Sell: decimal.NewFromInt(1750), Mid: decimal.NewFromInt(1745), UpdatedAt: now, Source: "dolarapi"},
			UpdatedAt: now,
			Source:    "dolarapi",
		},
	}

	r := newMarketTestRouter(userId, provider)

	// 1. GET /api/v1/market/fx
	rec := do(t, r, "GET", "/api/v1/market/fx", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	fx := decode[dto.FXRatesResponse](t, rec)
	require.NotNil(t, fx.Blue)
	assert.Equal(t, 1705.0, fx.Blue.Sell)
	assert.Equal(t, 1650.0, fx.Mep.Sell)
	assert.Equal(t, 1750.0, fx.Ccl.Sell)

	// 2. GET /api/v1/market/quotes
	rec = do(t, r, "GET", "/api/v1/market/quotes?symbols=CRYPTO:BTC,CEDEAR:AAPL,STOCK:NOEXIST&fx=BLUE", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	qResp := decode[dto.MarketQuotesResponse](t, rec)
	require.Len(t, qResp.Quotes, 2)
	assert.Equal(t, []string{"STOCK:NOEXIST"}, qResp.Missing)
	assert.Equal(t, "BLUE", *qResp.Quotes[1].FxRateUsed)

	// Validation errors on /market/quotes
	rec = do(t, r, "GET", "/api/v1/market/quotes", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = do(t, r, "GET", "/api/v1/market/quotes?symbols=BADFORMAT&fx=WRONG", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	prob := decode[middleware.ProblemDetail](t, rec)
	assert.Len(t, prob.Errors, 2)

	// 3. Create MARKET holdings (BTC + ON) and query /market/portfolio-quotes
	rec = do(t, r, "POST", "/api/v1/holdings", json.RawMessage(`{
		"name": "Bitcoin",
		"assetClass": "Crypto",
		"platform": "Binance",
		"pricingMode": "MARKET",
		"quantity": 0.1,
		"instrument": {"kind": "CRYPTO", "symbol": "BTC"}
	}`))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	btcHolding := decode[dto.HoldingResponse](t, rec)
	assert.Equal(t, "MARKET", btcHolding.PricingMode)
	assert.Equal(t, 9000.0, btcHolding.ValueUsd)
	require.NotNil(t, btcHolding.LiveQuote)
	assert.Equal(t, "binance", btcHolding.LiveQuote.Source)

	rec = do(t, r, "POST", "/api/v1/holdings", json.RawMessage(`{
		"name": "ON AEC3D",
		"assetClass": "Fixed Income",
		"platform": "PPI",
		"pricingMode": "MARKET",
		"quantity": 1000,
		"instrument": {"kind": "ARG_ON", "symbol": "AEC3D"}
	}`))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	onHolding := decode[dto.HoldingResponse](t, rec)
	assert.Equal(t, 1025.0, onHolding.ValueUsd) // (1000 / 100) * 102.5

	// PATCH quantity
	rec = do(t, r, "PATCH", "/api/v1/holdings/"+btcHolding.Id, json.RawMessage(`{"quantity": 0.2}`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	patched := decode[dto.HoldingResponse](t, rec)
	assert.Equal(t, 18000.0, patched.ValueUsd)

	// GET /api/v1/market/portfolio-quotes returns ONLY held tickers (BTC & AEC3D, not AAPL)
	rec = do(t, r, "GET", "/api/v1/market/portfolio-quotes", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	pq := decode[dto.PortfolioQuotesResponse](t, rec)
	assert.Len(t, pq.Quotes, 2)

	// Validation error on missing quantity/instrument when pricingMode=MARKET
	rec = do(t, r, "POST", "/api/v1/holdings", json.RawMessage(`{
		"name": "Bad",
		"assetClass": "Crypto",
		"platform": "Binance",
		"pricingMode": "MARKET"
	}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 503 when FX fails and no cache exists
	failRouter := newMarketTestRouter(userId, &stubMarketProvider{fxErr: errors.New("down")})
	rec = do(t, failRouter, "GET", "/api/v1/market/fx", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
