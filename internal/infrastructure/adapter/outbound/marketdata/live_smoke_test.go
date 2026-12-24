package marketdata

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCompositeProvider_LiveSmoke exercises the real public APIs (Binance, DolarAPI, Data912, Yahoo)
// when RUN_LIVE_MARKET_TESTS=1 is set.
func TestCompositeProvider_LiveSmoke(t *testing.T) {
	if os.Getenv("RUN_LIVE_MARKET_TESTS") != "1" {
		t.Skip("set RUN_LIVE_MARKET_TESTS=1 to run live upstream API smoke test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	p := NewCompositeProvider(CompositeConfig{})

	fx, err := p.FetchFXRates(ctx)
	require.NoError(t, err)
	require.NotNil(t, fx.Blue)
	require.NotNil(t, fx.Mep)
	require.NotNil(t, fx.Ccl)
	t.Logf("FX (%s): Blue=%s MEP=%s CCL=%s", fx.Source, fx.Blue.Sell, fx.Mep.Sell, fx.Ccl.Sell)

	keys := []model.InstrumentKey{
		{Kind: model.AssetKindCrypto, Symbol: "BTC"},
		{Kind: model.AssetKindCrypto, Symbol: "ETH"},
		{Kind: model.AssetKindCEDEAR, Symbol: "AAPL"},
		{Kind: model.AssetKindCEDEAR, Symbol: "AMD"},
		{Kind: model.AssetKindArgON, Symbol: "AEC3D"},
		{Kind: model.AssetKindArgBond, Symbol: "AE38"},
		{Kind: model.AssetKindStock, Symbol: "NVDA"},
		{Kind: model.AssetKindStock, Symbol: "CSPX.L"},
		{Kind: model.AssetKindFX, Symbol: "USD_BLUE"},
	}

	quotes, err := p.FetchQuotes(ctx, keys)
	require.NoError(t, err)
	for _, k := range keys {
		q, ok := quotes[k]
		require.True(t, ok, "expected live quote for %s", k.String())
		assert.True(t, q.Price.IsPositive(), "expected positive price for %s", k.String())
		t.Logf("%-16s = %s %s (source=%s)", k.String(), q.Price.String(), q.Currency, q.Source)
	}
	// Verify AMD CEDEAR was classified as ARS, not mistakenly USD!
	assert.Equal(t, model.CurrencyARS, quotes[model.InstrumentKey{Kind: model.AssetKindCEDEAR, Symbol: "AMD"}].Currency)
	// Verify AEC3D ON was classified as USD!
	assert.Equal(t, model.CurrencyUSD, quotes[model.InstrumentKey{Kind: model.AssetKindArgON, Symbol: "AEC3D"}].Currency)
}
