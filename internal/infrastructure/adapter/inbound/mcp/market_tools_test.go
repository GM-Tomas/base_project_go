package mcp_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
	mcpAdapter "github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/mcp"
	"github.com/google/uuid"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubMarketUseCase struct{}

func (s *stubMarketUseCase) GetFXRates(_ context.Context, _ bool) (model.FXRates, error) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	return model.FXRates{
		Blue:      &model.FXRateQuote{Buy: decimal.NewFromInt(1685), Sell: decimal.NewFromInt(1705), Mid: decimal.NewFromInt(1695), UpdatedAt: now, Source: "dolarapi"},
		Mep:       &model.FXRateQuote{Buy: decimal.NewFromInt(1640), Sell: decimal.NewFromInt(1650), Mid: decimal.NewFromInt(1645), UpdatedAt: now, Source: "dolarapi"},
		Ccl:       &model.FXRateQuote{Buy: decimal.NewFromInt(1740), Sell: decimal.NewFromInt(1750), Mid: decimal.NewFromInt(1745), UpdatedAt: now, Source: "dolarapi"},
		UpdatedAt: now,
		Source:    "dolarapi",
	}, nil
}

func (s *stubMarketUseCase) GetQuotes(ctx context.Context, keys []model.InstrumentKey, _ *model.FXRateType, _ bool) (inbound.MarketQuotesResult, error) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	fx, _ := s.GetFXRates(ctx, false)
	quotes := make([]inbound.ResolvedQuote, 0, len(keys))
	for _, k := range keys {
		switch k {
		case model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: "BTC"}:
			px := decimal.NewFromInt(95000)
			quotes = append(quotes, inbound.ResolvedQuote{
				Key: k, Price: px, Currency: model.CurrencyUSD, PriceUsd: &px, Source: "binance", QuotedAt: now,
			})
		case model.InstrumentKey{Kind: model.AssetKindCEDEAR, Symbol: "AAPL"}:
			px := decimal.NewFromInt(17500)
			usd := decimal.NewFromInt(10)
			quotes = append(quotes, inbound.ResolvedQuote{
				Key: k, Price: px, Currency: model.CurrencyARS, PriceUsd: &usd, Source: "data912", QuotedAt: now,
			})
		case model.InstrumentKey{Kind: model.AssetKindArgON, Symbol: "AEC3D"}:
			px := decimal.NewFromFloat(102.5)
			quotes = append(quotes, inbound.ResolvedQuote{
				Key: k, Price: px, Currency: model.CurrencyUSD, PriceUsd: &px, Source: "data912", QuotedAt: now,
			})
		}
	}
	return inbound.MarketQuotesResult{
		Quotes:      quotes,
		Missing:     []model.InstrumentKey{},
		FXRates:     &fx,
		EvaluatedAt: now,
	}, nil
}

func (s *stubMarketUseCase) GetPortfolioQuotes(ctx context.Context, _ model.UserId, _ bool) (inbound.PortfolioQuotesResult, error) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	fx, _ := s.GetFXRates(ctx, false)
	px := decimal.NewFromInt(95000)
	return inbound.PortfolioQuotesResult{
		Quotes: []inbound.ResolvedQuote{{
			Key: model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: "BTC"}, Price: px, Currency: model.CurrencyUSD, PriceUsd: &px, Source: "binance", QuotedAt: now,
		}},
		Missing:     []model.InstrumentKey{},
		FXRates:     fx,
		EvaluatedAt: now,
	}, nil
}

type recordingHoldingsStub struct {
	stubHoldings
	updated []inbound.UpdateHoldingCommand
}

func (s *recordingHoldingsStub) UpdateHolding(ctx context.Context, cmd inbound.UpdateHoldingCommand) (model.Holding, error) {
	s.updated = append(s.updated, cmd)
	return s.stubHoldings.UpdateHolding(ctx, cmd)
}

type recordingPrefsStub struct {
	prefs model.Preferences
	last  inbound.PreferencesCommand
}

func (s *recordingPrefsStub) GetPreferences(_ context.Context, _ model.UserId) (model.Preferences, error) {
	if s.prefs.ArsFxRate == "" {
		return model.DefaultPreferences(), nil
	}
	return s.prefs, nil
}

func (s *recordingPrefsStub) ReplacePreferences(_ context.Context, _ model.UserId, cmd inbound.PreferencesCommand) (model.Preferences, error) {
	s.last = cmd
	out := model.DefaultPreferences()
	if cmd.ArsFxRate != "" {
		parsed, err := model.ParseArsFxRatePreference(cmd.ArsFxRate)
		if err != nil {
			return model.Preferences{}, err
		}
		out.ArsFxRate = parsed
	}
	s.prefs = out
	return out, nil
}

func TestMCPMarketTools(t *testing.T) {
	userId := model.NewUserId(uuid.New())
	srv := mcpAdapter.NewServer(mcpAdapter.Dependencies{
		Market: &stubMarketUseCase{},
	})

	t1, t2 := sdkmcp.NewInMemoryTransports()
	ctx := middleware.WithUser(context.Background(), userId)
	ss, err := srv.Connect(ctx, t1, nil)
	require.NoError(t, err)
	defer ss.Close()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(ctx, t2, nil)
	require.NoError(t, err)
	defer cs.Close()

	res, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "get_fx_rates"})
	require.NoError(t, err)
	assert.False(t, res.IsError)

	res, err = cs.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_market_quotes",
		Arguments: map[string]any{"symbols": []string{"CRYPTO:BTC"}},
	})
	require.NoError(t, err)
	assert.False(t, res.IsError)

	res, err = cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "get_portfolio_quotes"})
	require.NoError(t, err)
	assert.False(t, res.IsError)

	// Invalid symbol returns tool error
	res, err = cs.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_market_quotes",
		Arguments: map[string]any{"symbols": []string{"INVALID"}},
	})
	require.NoError(t, err)
	assert.True(t, res.IsError)
}

func TestMCPCreateUpdateMarketHoldingsAndPreferences(t *testing.T) {
	userId := model.NewUserId(uuid.New())
	holdingsStub := &recordingHoldingsStub{}
	prefsStub := &recordingPrefsStub{}
	srv := mcpAdapter.NewServer(mcpAdapter.Dependencies{
		Holdings:    holdingsStub,
		Preferences: prefsStub,
		Market:      &stubMarketUseCase{},
	})

	t1, t2 := sdkmcp.NewInMemoryTransports()
	ctx := middleware.WithUser(context.Background(), userId)
	ss, err := srv.Connect(ctx, t1, nil)
	require.NoError(t, err)
	defer ss.Close()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(ctx, t2, nil)
	require.NoError(t, err)
	defer cs.Close()

	// 1. dryRun=true previews MANUAL + live-priced MARKET items (BTC, CEDEAR, ON, ARS cash)
	//    $500 manual + 0.1 BTC ($9,500) + 10 AAPL CEDEAR ($100 @ 1750 CCL) + 1000 ON AEC3D ($1,025) + 1,650,000 ARS ($1,000 @ 1650 MEP) = $12,125
	dryRes, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_holdings",
		Arguments: map[string]any{
			"dryRun": true,
			"items": []map[string]any{
				{"name": "USD Cash", "assetClass": "Cash", "platform": "Bank", "valueUsd": 500},
				{"name": "Bitcoin", "assetClass": "Crypto", "platform": "Binance", "pricingMode": "MARKET", "quantity": 0.1, "instrument": map[string]any{"kind": "CRYPTO", "symbol": "BTC"}},
				{"name": "Apple CEDEAR", "assetClass": "Equity", "platform": "IOL", "quantity": 10, "instrument": map[string]any{"kind": "CEDEAR", "symbol": "AAPL"}},
				{"name": "ON AEC3D", "assetClass": "Fixed Income", "platform": "PPI", "pricingMode": "MARKET", "quantity": 1000, "instrument": map[string]any{"kind": "ARG_ON", "symbol": "AEC3D"}},
				{"name": "Pesos MP", "assetClass": "Cash", "platform": "Mercado Pago", "pricingMode": "MARKET", "quantity": 1650000, "instrument": map[string]any{"kind": "FX", "symbol": "ARS"}},
			},
		},
	})
	require.NoError(t, err)
	require.False(t, dryRes.IsError, "unexpected error: %+v", dryRes.Content)
	raw, err := json.Marshal(dryRes.StructuredContent)
	require.NoError(t, err)
	var dryOut mcpAdapter.CreateHoldingsOutput
	require.NoError(t, json.Unmarshal(raw, &dryOut))
	assert.True(t, dryOut.DryRun)
	assert.Equal(t, 5, dryOut.Count)
	assert.Equal(t, 12125.0, dryOut.AddedValueUsd)
	assert.Empty(t, holdingsStub.created)

	// 2. Commit create_holdings forwards pricingMode, quantity, instrument (including auto-inferred MARKET when pricingMode omitted)
	createRes, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_holdings",
		Arguments: map[string]any{
			"items": []map[string]any{
				{"name": "Bitcoin", "assetClass": "Crypto", "platform": "Binance", "quantity": 0.25, "instrument": map[string]any{"kind": "CRYPTO", "symbol": "BTC"}},
				{"name": "Pesos", "assetClass": "Cash", "platform": "MP", "pricingMode": "MARKET", "quantity": 500000, "instrument": map[string]any{"kind": "FX", "symbol": "ARS", "fxRate": "BLUE"}},
			},
		},
	})
	require.NoError(t, err)
	require.False(t, createRes.IsError, "unexpected error: %+v", createRes.Content)
	require.Len(t, holdingsStub.created, 2)
	assert.Equal(t, "MARKET", holdingsStub.created[0].PricingMode)
	require.NotNil(t, holdingsStub.created[0].Quantity)
	assert.Equal(t, 0.25, *holdingsStub.created[0].Quantity)
	require.NotNil(t, holdingsStub.created[0].Instrument)
	assert.Equal(t, "CRYPTO", holdingsStub.created[0].Instrument.Kind)
	assert.Equal(t, "BTC", holdingsStub.created[0].Instrument.Symbol)
	require.NotNil(t, holdingsStub.created[1].Instrument)
	require.NotNil(t, holdingsStub.created[1].Instrument.FxRate)
	assert.Equal(t, "BLUE", *holdingsStub.created[1].Instrument.FxRate)

	// 3. create_holdings validation errors
	for _, tc := range []struct {
		name string
		item map[string]any
	}{
		{"bad pricingMode", map[string]any{"name": "X", "assetClass": "Crypto", "platform": "Binance", "pricingMode": "BOGUS"}},
		{"missing qty & instrument", map[string]any{"name": "X", "assetClass": "Crypto", "platform": "Binance", "pricingMode": "MARKET"}},
		{"negative quantity", map[string]any{"name": "X", "assetClass": "Crypto", "platform": "Binance", "pricingMode": "MARKET", "quantity": -1, "instrument": map[string]any{"kind": "CRYPTO", "symbol": "BTC"}}},
		{"bad instrument fields", map[string]any{"name": "X", "assetClass": "Crypto", "platform": "Binance", "pricingMode": "MARKET", "quantity": 1, "instrument": map[string]any{"kind": "NOPE", "symbol": "BAD SYM!", "quoteCurrency": "EUR", "pricingUnit": 50, "fxRate": "NOPE"}}},
	} {
		t.Run("create_"+tc.name, func(t *testing.T) {
			res, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{
				Name:      "create_holdings",
				Arguments: map[string]any{"items": []map[string]any{tc.item}},
			})
			require.NoError(t, err)
			assert.True(t, res.IsError)
		})
	}

	// 4. update_holding forwards pricingMode, quantity, instrument
	hid := model.NewHoldingId().String()
	updRes, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "update_holding",
		Arguments: map[string]any{
			"id":                hid,
			"pricingMode":       "MARKET",
			"quantity":          0.5,
			"instrument":        map[string]any{"kind": "CRYPTO", "symbol": "ETH"},
			"valueChangeReason": "CASH_FLOW",
		},
	})
	require.NoError(t, err)
	require.False(t, updRes.IsError, "unexpected error: %+v", updRes.Content)
	require.Len(t, holdingsStub.updated, 1)
	require.NotNil(t, holdingsStub.updated[0].PricingMode)
	assert.Equal(t, "MARKET", *holdingsStub.updated[0].PricingMode)
	assert.True(t, holdingsStub.updated[0].Quantity.Set)
	assert.Equal(t, 0.5, *holdingsStub.updated[0].Quantity.Value)
	assert.True(t, holdingsStub.updated[0].Instrument.Set)
	assert.Equal(t, "ETH", holdingsStub.updated[0].Instrument.Value.Symbol)

	// update_holding validation errors
	for _, args := range []map[string]any{
		{"id": hid, "pricingMode": ""},
		{"id": hid, "pricingMode": "INVALID"},
		{"id": hid, "quantity": -5},
		{"id": hid, "instrument": map[string]any{"kind": "BAD", "symbol": "BTC"}},
	} {
		res, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "update_holding", Arguments: args})
		require.NoError(t, err)
		assert.True(t, res.IsError)
	}

	// 5. update_preferences forwards arsFxRate
	prefRes, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "update_preferences",
		Arguments: map[string]any{"arsFxRate": "BLUE"},
	})
	require.NoError(t, err)
	require.False(t, prefRes.IsError, "unexpected error: %+v", prefRes.Content)
	rawPref, err := json.Marshal(prefRes.StructuredContent)
	require.NoError(t, err)
	var prefOut dto.PreferencesDocument
	require.NoError(t, json.Unmarshal(rawPref, &prefOut))
	assert.Equal(t, "BLUE", prefOut.ArsFxRate)
	assert.Equal(t, "BLUE", prefsStub.last.ArsFxRate)
}
