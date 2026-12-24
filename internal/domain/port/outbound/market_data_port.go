package outbound

import (
	"context"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
)

// MarketDataProvider fetches live quotes and Argentine FX rates from external market data APIs.
type MarketDataProvider interface {
	// FetchQuotes retrieves live quotes for the requested keys (only what's asked for).
	// Implementations return partial results when some keys succeed and others fail or aren't found.
	FetchQuotes(ctx context.Context, keys []model.InstrumentKey) (map[model.InstrumentKey]model.Quote, error)
	// FetchFXRates retrieves current Argentine USD/ARS exchange rates (Blue, MEP, CCL, Oficial, Cripto...).
	FetchFXRates(ctx context.Context) (model.FXRates, error)
}

// PriceCacheRepository is the shared L2 cache (MongoDB) keeping recent quotes and FX rates across
// serverless instances and providing a stale fallback if upstream APIs are temporarily unreachable.
type PriceCacheRepository interface {
	GetQuotes(ctx context.Context, keys []model.InstrumentKey) (map[model.InstrumentKey]model.Quote, error)
	UpsertQuotes(ctx context.Context, quotes []model.Quote) error
	GetFXRates(ctx context.Context) (*model.FXRates, error)
	UpsertFXRates(ctx context.Context, rates model.FXRates) error
}

// HoldingValuator enriches MARKET holdings with live/cached valuations, leaving MANUAL holdings untouched.
type HoldingValuator interface {
	ValuateHoldings(ctx context.Context, userId model.UserId, holdings []model.Holding) ([]model.Holding, error)
	ValuateHolding(ctx context.Context, userId model.UserId, holding model.Holding) (model.Holding, bool, error)
}
