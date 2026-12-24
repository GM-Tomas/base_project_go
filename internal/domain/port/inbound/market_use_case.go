package inbound

import (
	"context"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
)

// ResolvedQuote pairs a market quote with its USD-converted unit price.
type ResolvedQuote struct {
	Key           model.InstrumentKey
	Price         decimal.Decimal
	Currency      string
	PriceUsd      *decimal.Decimal
	FxRateUsed    *model.FXRateType
	FxRateValue   *decimal.Decimal
	ChangePct     *decimal.Decimal
	Source        string
	QuotedAt      time.Time
	Stale         bool
}

// MarketQuotesResult is the answer to GET /market/quotes.
type MarketQuotesResult struct {
	Quotes      []ResolvedQuote
	Missing     []model.InstrumentKey
	FXRates     *model.FXRates
	EvaluatedAt time.Time
}

// PortfolioQuotesResult is the answer to GET /market/portfolio-quotes: quotes strictly for the market
// instruments the user holds, plus current Argentine FX rates.
type PortfolioQuotesResult struct {
	Quotes      []ResolvedQuote
	Missing     []model.InstrumentKey
	FXRates     model.FXRates
	EvaluatedAt time.Time
}

// MarketUseCase serves live/cached quotes and Argentine FX rates.
type MarketUseCase interface {
	GetFXRates(ctx context.Context, forceRefresh bool) (model.FXRates, error)
	GetQuotes(ctx context.Context, keys []model.InstrumentKey, fxOverride *model.FXRateType, forceRefresh bool) (MarketQuotesResult, error)
	GetPortfolioQuotes(ctx context.Context, userId model.UserId, forceRefresh bool) (PortfolioQuotesResult, error)
}
