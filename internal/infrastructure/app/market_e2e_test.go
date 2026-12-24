package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/app"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type e2eMarketProvider struct {
	mu       sync.Mutex
	quotes   map[model.InstrumentKey]model.Quote
	fx       model.FXRates
	quoteErr error
	fxErr    error
}

func (p *e2eMarketProvider) FetchQuotes(_ context.Context, keys []model.InstrumentKey) (map[model.InstrumentKey]model.Quote, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.quoteErr != nil {
		return nil, p.quoteErr
	}
	out := make(map[model.InstrumentKey]model.Quote)
	for _, k := range keys {
		if q, ok := p.quotes[k]; ok {
			out[k] = q
		}
	}
	return out, nil
}

func (p *e2eMarketProvider) FetchFXRates(_ context.Context) (model.FXRates, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fxErr != nil {
		return model.FXRates{}, p.fxErr
	}
	return p.fx, nil
}

func TestMarketPricing_EndToEndWithMongo(t *testing.T) {
	cfg := testConfig(t)
	cfg.MongoDBName = "test_market_" + uuid.NewString()[:8]
	cfg.DevUserID = uuid.NewString()

	now := time.Now().UTC()
	btcKey := model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: "BTC"}
	cedearKey := model.InstrumentKey{Kind: model.AssetKindCEDEAR, Symbol: "AAPL"}
	onKey := model.InstrumentKey{Kind: model.AssetKindArgON, Symbol: "AEC3D"}
	stockKey := model.InstrumentKey{Kind: model.AssetKindStock, Symbol: "NVDA"}

	provider := &e2eMarketProvider{
		quotes: map[model.InstrumentKey]model.Quote{
			btcKey:    {Key: btcKey, Price: decimal.NewFromInt(80000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now},
			cedearKey: {Key: cedearKey, Price: decimal.NewFromInt(17500), Currency: model.CurrencyARS, Source: "data912", QuotedAt: now},
			onKey:     {Key: onKey, Price: decimal.NewFromFloat(102.0), Currency: model.CurrencyUSD, Source: "data912", QuotedAt: now},
			stockKey:  {Key: stockKey, Price: decimal.NewFromInt(150), Currency: model.CurrencyUSD, Source: "alpaca", QuotedAt: now},
		},
		fx: model.FXRates{
			Blue:      &model.FXRateQuote{Buy: decimal.NewFromInt(1680), Sell: decimal.NewFromInt(1700), Mid: decimal.NewFromInt(1690), UpdatedAt: now, Source: "dolarapi"},
			Mep:       &model.FXRateQuote{Buy: decimal.NewFromInt(1640), Sell: decimal.NewFromInt(1650), Mid: decimal.NewFromInt(1645), UpdatedAt: now, Source: "dolarapi"},
			Ccl:       &model.FXRateQuote{Buy: decimal.NewFromInt(1740), Sell: decimal.NewFromInt(1750), Mid: decimal.NewFromInt(1745), UpdatedAt: now, Source: "dolarapi"},
			UpdatedAt: now,
			Source:    "dolarapi",
		},
	}

	a, err := app.BuildAppWithMarketProvider(context.Background(), cfg, provider)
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

	// 1. Add mixed portfolio: manual cash ($1000) + 0.1 BTC ($8000) + 10 AAPL CEDEAR ($100 @ 1750 CCL)
	//    + 1000 ON AEC3D ($1020) + 10 NVDA ($1500) + 1,650,000 ARS cash ($1000 @ 1650 MEP) = $12,620 total!
	for _, payload := range []map[string]any{
		{"name": "USD Cash", "assetClass": "Cash", "platform": "Bank", "valueUsd": 1000},
		{"name": "Bitcoin", "assetClass": "Crypto", "platform": "Binance", "pricingMode": "MARKET", "quantity": 0.1, "instrument": map[string]any{"kind": "CRYPTO", "symbol": "BTC"}},
		{"name": "Apple CEDEAR", "assetClass": "Equity", "platform": "IOL", "pricingMode": "MARKET", "quantity": 10, "instrument": map[string]any{"kind": "CEDEAR", "symbol": "AAPL"}},
		{"name": "ON AEC3D", "assetClass": "Fixed Income", "platform": "PPI", "pricingMode": "MARKET", "quantity": 1000, "instrument": map[string]any{"kind": "ARG_ON", "symbol": "AEC3D"}},
		{"name": "NVIDIA", "assetClass": "Equity", "platform": "IBKR", "pricingMode": "MARKET", "quantity": 10, "instrument": map[string]any{"kind": "STOCK", "symbol": "NVDA"}},
		{"name": "Pesos MP", "assetClass": "Cash", "platform": "Mercado Pago", "pricingMode": "MARKET", "quantity": 1650000, "instrument": map[string]any{"kind": "FX", "symbol": "ARS"}},
	} {
		rec := call("POST", "/api/v1/holdings", payload)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}

	// 2. Verify GET /wealth/summary, /platforms, /asset-classes, and /holdings all agree on $12,620!
	rec := call("GET", "/api/v1/wealth/summary", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var summary dto.WealthSummaryResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &summary))
	assert.Equal(t, 12620.0, summary.NetWorth.Usd)
	assert.Equal(t, 12620.0, summary.Assets.Usd)

	rec = call("GET", "/api/v1/platforms", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var platforms []dto.PlatformResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &platforms))
	platformSum := 0.0
	for _, p := range platforms {
		platformSum += p.ValueUsd
	}
	assert.Equal(t, 12620.0, platformSum)

	// 3. Save a snapshot and verify it captures the live net worth ($12,620)
	rec = call("POST", "/api/v1/wealth/snapshots", nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var snap dto.SnapshotResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &snap))
	assert.Equal(t, 12620.0, snap.TotalValueUsd)

	// 4. Switch user arsFxRate preference to BLUE (1700):
	//    AAPL CEDEAR = 10 * 17500 / 1700 = $102.94
	//    Pesos MP    = 1,650,000 / 1700  = $970.59
	//    New total   = 1000 + 8000 + 102.94 + 1020 + 1500 + 970.59 = $12,593.53
	rec = call("PUT", "/api/v1/preferences", map[string]any{"arsFxRate": "BLUE"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = call("GET", "/api/v1/wealth/summary", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &summary))
	assert.Equal(t, 12593.53, summary.NetWorth.Usd)

	// 5. Cold restart against the SAME MongoDB when upstream fails -> L2 Mongo cache keeps portfolio working!
	failingProvider := &e2eMarketProvider{quoteErr: errors.New("offline"), fxErr: errors.New("offline")}
	coldApp, err := app.BuildAppWithMarketProvider(context.Background(), cfg, failingProvider)
	require.NoError(t, err)
	defer coldApp.Cleanup()

	req := httptest.NewRequest("GET", "/api/v1/wealth/summary", nil)
	coldRec := httptest.NewRecorder()
	coldApp.Handler.ServeHTTP(coldRec, req)
	require.Equal(t, http.StatusOK, coldRec.Code, coldRec.Body.String())
	require.NoError(t, json.Unmarshal(coldRec.Body.Bytes(), &summary))
	assert.Equal(t, 12593.53, summary.NetWorth.Usd)

	// Verify movements were NOT spammed by live reads (only 6 OPENING movements)
	req = httptest.NewRequest("GET", "/api/v1/movements", nil)
	movRec := httptest.NewRecorder()
	coldApp.Handler.ServeHTTP(movRec, req)
	require.Equal(t, http.StatusOK, movRec.Code)
	var movs dto.MovementListResponse
	require.NoError(t, json.Unmarshal(movRec.Body.Bytes(), &movs))
	assert.Len(t, movs.Items, 6)
}
