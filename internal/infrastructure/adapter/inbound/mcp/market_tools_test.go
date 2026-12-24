package mcp_test

import (
	"context"
	"testing"
	"time"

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
		UpdatedAt: now,
		Source:    "dolarapi",
	}, nil
}

func (s *stubMarketUseCase) GetQuotes(_ context.Context, keys []model.InstrumentKey, _ *model.FXRateType, _ bool) (inbound.MarketQuotesResult, error) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	px := decimal.NewFromInt(95000)
	return inbound.MarketQuotesResult{
		Quotes: []inbound.ResolvedQuote{{
			Key: keys[0], Price: px, Currency: model.CurrencyUSD, PriceUsd: &px, Source: "binance", QuotedAt: now,
		}},
		Missing:     []model.InstrumentKey{},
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
