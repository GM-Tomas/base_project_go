package model

import (
	"math"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePricingMode(t *testing.T) {
	m, err := ParsePricingMode("")
	require.NoError(t, err)
	assert.Equal(t, PricingModeManual, m)

	m, err = ParsePricingMode("market")
	require.NoError(t, err)
	assert.Equal(t, PricingModeMarket, m)

	m, err = ParsePricingMode(" MANUAL ")
	require.NoError(t, err)
	assert.Equal(t, PricingModeManual, m)

	_, err = ParsePricingMode("AUTO")
	assert.ErrorIs(t, err, ErrUnknownPricingMode)
}

func TestAssetKindHelpers(t *testing.T) {
	for _, k := range AssetKinds {
		parsed, err := ParseAssetKind(string(k))
		require.NoError(t, err)
		assert.Equal(t, k, parsed)
	}
	_, err := ParseAssetKind("REAL_ESTATE")
	assert.ErrorIs(t, err, ErrUnknownAssetKind)

	assert.Equal(t, 100, AssetKindArgON.DefaultPricingUnit())
	assert.Equal(t, 100, AssetKindArgBond.DefaultPricingUnit())
	assert.Equal(t, 100, AssetKindArgNote.DefaultPricingUnit())
	assert.Equal(t, 1, AssetKindCEDEAR.DefaultPricingUnit())
	assert.Equal(t, 1, AssetKindCrypto.DefaultPricingUnit())
	assert.Equal(t, 1, AssetKindStock.DefaultPricingUnit())

	assert.True(t, AssetKindCEDEAR.IsBYMA())
	assert.True(t, AssetKindArgON.IsBYMA())
	assert.True(t, AssetKindArgBond.IsBYMA())
	assert.True(t, AssetKindArgNote.IsBYMA())
	assert.True(t, AssetKindArgStock.IsBYMA())
	assert.False(t, AssetKindCrypto.IsBYMA())
	assert.False(t, AssetKindStock.IsBYMA())
	assert.False(t, AssetKindFX.IsBYMA())
}

func TestFXRateAndPreferenceParsing(t *testing.T) {
	for _, r := range FXRateTypes {
		parsed, err := ParseFXRateType(string(r))
		require.NoError(t, err)
		assert.Equal(t, r, parsed)
	}
	_, err := ParseFXRateType("TURISTA")
	assert.ErrorIs(t, err, ErrUnknownFXRateType)

	for _, p := range ArsFxRatePreferences {
		parsed, err := ParseArsFxRatePreference(string(p))
		require.NoError(t, err)
		assert.Equal(t, p, parsed)
	}
	_, err = ParseArsFxRatePreference("INVALID")
	assert.ErrorIs(t, err, ErrUnknownArsFxRatePref)
}

func TestInstrumentAndQuantityValidation(t *testing.T) {
	sym, err := NormalizeSymbol(" cspx.l ")
	require.NoError(t, err)
	assert.Equal(t, "CSPX.L", sym)

	_, err = NormalizeSymbol("")
	assert.ErrorIs(t, err, ErrInvalidSymbol)
	_, err = NormalizeSymbol("BTC/USD")
	assert.ErrorIs(t, err, ErrInvalidSymbol)
	_, err = NormalizeSymbol("ABCDEFGHIJKLMNOPQRSTUVWXY") // 25 chars
	assert.ErrorIs(t, err, ErrInvalidSymbol)

	ccy, err := ParseQuoteCurrency(" ars ")
	require.NoError(t, err)
	assert.Equal(t, CurrencyARS, ccy)
	_, err = ParseQuoteCurrency("EUR")
	assert.ErrorIs(t, err, ErrInvalidQuoteCurrency)

	qty, err := NewQuantityFromFloat(0.123456789)
	require.NoError(t, err)
	assert.Equal(t, "0.12345679", qty.String())

	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), 1e16} {
		_, err := NewQuantityFromFloat(bad)
		assert.ErrorIs(t, err, ErrInvalidQuantity)
	}

	k, err := ParseInstrumentKey("arg_on:aec3d")
	require.NoError(t, err)
	assert.Equal(t, InstrumentKey{Kind: AssetKindArgON, Symbol: "AEC3D"}, k)
	assert.Equal(t, "ARG_ON:AEC3D", k.String())

	_, err = ParseInstrumentKey("BTC")
	assert.ErrorIs(t, err, ErrInvalidInstrumentKey)

	blue := FXRateBlue
	inst, err := NewInstrument(AssetKindArgON, "ymcqo", "ARS", 0, &blue)
	require.NoError(t, err)
	assert.Equal(t, 100, inst.PricingUnit)
	assert.Equal(t, "YMCQO", inst.Symbol)
	assert.Equal(t, FXRateBlue, *inst.FxRate)
	assert.Equal(t, InstrumentKey{Kind: AssetKindArgON, Symbol: "YMCQO"}, inst.Key())

	_, err = NewInstrument(AssetKindCEDEAR, "AAPL", "", 50, nil)
	assert.ErrorIs(t, err, ErrInvalidPricingUnit)

	other := inst
	assert.True(t, SameInstrument(&inst, &other))
	mep := FXRateMEP
	other.FxRate = &mep
	assert.False(t, SameInstrument(&inst, &other))
	assert.False(t, SameInstrument(&inst, nil))
	assert.True(t, SameInstrument(nil, nil))

	q1 := decimal.NewFromFloat(1.5)
	q2 := decimal.NewFromFloat(1.500)
	assert.True(t, SameQuantity(&q1, &q2))
	assert.False(t, SameQuantity(&q1, nil))
}

func TestFXRatesLookup(t *testing.T) {
	now := time.Now().UTC()
	rates := FXRates{
		Blue:    &FXRateQuote{Buy: decimal.NewFromInt(1685), Sell: decimal.NewFromInt(1705), Mid: decimal.NewFromInt(1695), UpdatedAt: now, Source: "dolarapi"},
		Mep:     &FXRateQuote{Buy: decimal.NewFromInt(1650), Sell: decimal.Zero, Mid: decimal.NewFromInt(1655), UpdatedAt: now, Source: "dolarapi"},
		Ccl:     &FXRateQuote{Buy: decimal.NewFromInt(1740), Sell: decimal.Zero, Mid: decimal.Zero, UpdatedAt: now, Source: "dolarapi"},
		Oficial: &FXRateQuote{Buy: decimal.NewFromInt(1605), Sell: decimal.NewFromInt(1655), Mid: decimal.NewFromInt(1630), UpdatedAt: now, Source: "dolarapi"},
		Cripto:  &FXRateQuote{Buy: decimal.NewFromInt(1745), Sell: decimal.NewFromInt(1755), Mid: decimal.NewFromInt(1750), UpdatedAt: now, Source: "dolarapi"},
	}

	v, ok := rates.RateFor(FXRateBlue)
	require.True(t, ok)
	assert.Equal(t, "1705", v.String())

	v, ok = rates.RateFor(FXRateMEP)
	require.True(t, ok)
	assert.Equal(t, "1655", v.String())

	v, ok = rates.RateFor(FXRateCCL)
	require.True(t, ok)
	assert.Equal(t, "1740", v.String())

	q, ok := rates.QuoteForSymbol("USD_BLUE")
	require.True(t, ok)
	assert.Equal(t, "1705", q.Effective().String())

	_, ok = rates.QuoteForSymbol("USD_TARJETA")
	assert.False(t, ok)
}
