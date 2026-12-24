package service

import (
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sampleFX(now time.Time) model.FXRates {
	return model.FXRates{
		Blue:    &model.FXRateQuote{Buy: decimal.NewFromInt(1680), Sell: decimal.NewFromInt(1700), Mid: decimal.NewFromInt(1690), UpdatedAt: now, Source: "dolarapi"},
		Mep:     &model.FXRateQuote{Buy: decimal.NewFromInt(1640), Sell: decimal.NewFromInt(1650), Mid: decimal.NewFromInt(1645), UpdatedAt: now, Source: "dolarapi"},
		Ccl:     &model.FXRateQuote{Buy: decimal.NewFromInt(1740), Sell: decimal.NewFromInt(1750), Mid: decimal.NewFromInt(1745), UpdatedAt: now, Source: "dolarapi"},
		Oficial: &model.FXRateQuote{Buy: decimal.NewFromInt(1600), Sell: decimal.NewFromInt(1650), Mid: decimal.NewFromInt(1625), UpdatedAt: now, Source: "dolarapi"},
		Cripto:  &model.FXRateQuote{Buy: decimal.NewFromInt(1730), Sell: decimal.NewFromInt(1740), Mid: decimal.NewFromInt(1735), UpdatedAt: now, Source: "dolarapi"},
		UpdatedAt: now,
		Source:    "dolarapi",
	}
}

func marketHolding(qty float64, inst model.Instrument, fallbackUsd float64) model.Holding {
	q := decimal.NewFromFloat(qty)
	return model.Holding{
		Id:          model.NewHoldingId(),
		UserId:      model.NewUserId(uuid.New()),
		Name:        inst.Symbol,
		AssetClass:  model.MustAssetClass("Equity"),
		Platform:    model.MustPlatformName("Broker"),
		Value:       model.MustMoneyFromFloat(fallbackUsd),
		PricingMode: model.PricingModeMarket,
		Quantity:    &q,
		Instrument:  &inst,
		UpdatedAt:   time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
	}
}

func TestResolveFXRateTypePrecedence(t *testing.T) {
	blue := model.FXRateBlue
	cedear := model.Instrument{Kind: model.AssetKindCEDEAR, Symbol: "AAPL"}
	on := model.Instrument{Kind: model.AssetKindArgON, Symbol: "AEC3O"}

	assert.Equal(t, model.FXRateCCL, ResolveFXRateType(cedear, model.ArsFxRateAuto))
	assert.Equal(t, model.FXRateMEP, ResolveFXRateType(on, model.ArsFxRateAuto))
	assert.Equal(t, model.FXRateBlue, ResolveFXRateType(cedear, model.ArsFxRateBlue))

	cedearWithOverride := model.Instrument{Kind: model.AssetKindCEDEAR, Symbol: "AAPL", FxRate: &blue}
	assert.Equal(t, model.FXRateBlue, ResolveFXRateType(cedearWithOverride, model.ArsFxRateMEP))
}

func TestValuateHolding_AllAssetKinds(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	fx := sampleFX(now)

	t.Run("MANUAL holding is untouched", func(t *testing.T) {
		h := model.Holding{
			Value:       model.MustMoneyFromFloat(1234.56),
			PricingMode: model.PricingModeManual,
		}
		got, live := ValuateHolding(h, nil, fx, model.ArsFxRateAuto, now)
		assert.False(t, live)
		assert.Equal(t, 1234.56, got.Value.Float64())
		assert.Nil(t, got.LiveQuote)
	})

	t.Run("CRYPTO BTC in USD", func(t *testing.T) {
		inst, _ := model.NewInstrument(model.AssetKindCrypto, "BTC", "", 0, nil)
		h := marketHolding(0.25, inst, 0)
		q := &model.Quote{
			Key:      inst.Key(),
			Price:    decimal.NewFromFloat(80000.40),
			Currency: model.CurrencyUSD,
			Source:   "binance",
			QuotedAt: now,
		}
		got, live := ValuateHolding(h, q, fx, model.ArsFxRateAuto, now)
		require.True(t, live)
		assert.Equal(t, 20000.10, got.Value.Float64())
		require.NotNil(t, got.LiveQuote)
		assert.Equal(t, "binance", got.LiveQuote.Source)
		assert.Nil(t, got.LiveQuote.FxRateUsed)
		assert.False(t, got.LiveQuote.Stale)
	})

	t.Run("CEDEAR in ARS uses CCL by default", func(t *testing.T) {
		inst, _ := model.NewInstrument(model.AssetKindCEDEAR, "AAPL", "", 0, nil)
		h := marketHolding(10, inst, 0)
		q := &model.Quote{
			Key:      inst.Key(),
			Price:    decimal.NewFromInt(17500), // 17500 ARS / 1750 CCL = $10 each -> $100
			Currency: model.CurrencyARS,
			Source:   "data912",
			QuotedAt: now,
		}
		got, live := ValuateHolding(h, q, fx, model.ArsFxRateAuto, now)
		require.True(t, live)
		assert.Equal(t, 100.00, got.Value.Float64())
		require.NotNil(t, got.LiveQuote.FxRateUsed)
		assert.Equal(t, model.FXRateCCL, *got.LiveQuote.FxRateUsed)
	})

	t.Run("ARG_ON in ARS divides by 100 VN and uses MEP by default", func(t *testing.T) {
		inst, _ := model.NewInstrument(model.AssetKindArgON, "AEC3O", "", 0, nil)
		assert.Equal(t, 100, inst.PricingUnit)
		h := marketHolding(1000, inst, 0) // 1000 VN -> 10 * price
		q := &model.Quote{
			Key:      inst.Key(),
			Price:    decimal.NewFromInt(165000), // 165,000 ARS / 1650 MEP = $100 per 100 VN -> $1,000
			Currency: model.CurrencyARS,
			Source:   "data912",
			QuotedAt: now,
		}
		got, live := ValuateHolding(h, q, fx, model.ArsFxRateAuto, now)
		require.True(t, live)
		assert.Equal(t, 1000.00, got.Value.Float64())
		require.NotNil(t, got.LiveQuote.FxRateUsed)
		assert.Equal(t, model.FXRateMEP, *got.LiveQuote.FxRateUsed)
	})

	t.Run("ARG_ON in USD divides by 100 VN directly", func(t *testing.T) {
		inst, _ := model.NewInstrument(model.AssetKindArgON, "AEC3D", "", 0, nil)
		h := marketHolding(500, inst, 0)
		q := &model.Quote{
			Key:      inst.Key(),
			Price:    decimal.NewFromFloat(102.50), // (500 / 100) * 102.50 = $512.50
			Currency: model.CurrencyUSD,
			Source:   "data912",
			QuotedAt: now,
		}
		got, live := ValuateHolding(h, q, fx, model.ArsFxRateAuto, now)
		require.True(t, live)
		assert.Equal(t, 512.50, got.Value.Float64())
		assert.Nil(t, got.LiveQuote.FxRateUsed)
	})

	t.Run("FX ARS cash converts via chosen dollar rate", func(t *testing.T) {
		blue := model.FXRateBlue
		inst, _ := model.NewInstrument(model.AssetKindFX, "ARS", "", 0, &blue)
		h := marketHolding(1700000, inst, 0) // 1,700,000 ARS / 1700 BLUE = $1,000
		got, live := ValuateHolding(h, nil, fx, model.ArsFxRateAuto, now)
		require.True(t, live)
		assert.Equal(t, 1000.00, got.Value.Float64())
		require.NotNil(t, got.LiveQuote.FxRateUsed)
		assert.Equal(t, model.FXRateBlue, *got.LiveQuote.FxRateUsed)
	})

	t.Run("FX USD is 1:1", func(t *testing.T) {
		inst, _ := model.NewInstrument(model.AssetKindFX, "USD", "", 0, nil)
		h := marketHolding(2500.50, inst, 0)
		got, live := ValuateHolding(h, nil, fx, model.ArsFxRateAuto, now)
		require.True(t, live)
		assert.Equal(t, 2500.50, got.Value.Float64())
		assert.Equal(t, "fixed", got.LiveQuote.Source)
	})

	t.Run("Missing quote falls back to stored value with stale flag", func(t *testing.T) {
		inst, _ := model.NewInstrument(model.AssetKindStock, "NVDA", "", 0, nil)
		h := marketHolding(5, inst, 650.00)
		got, live := ValuateHolding(h, nil, fx, model.ArsFxRateAuto, now)
		assert.False(t, live)
		assert.Equal(t, 650.00, got.Value.Float64())
		require.NotNil(t, got.LiveQuote)
		assert.True(t, got.LiveQuote.Stale)
		assert.Equal(t, "stored_fallback", got.LiveQuote.Source)
	})
}
