package service

import (
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
)

var oneDecimal = decimal.NewFromInt(1)

// ResolveFXRateType picks the ARS->USD exchange rate for an instrument:
// holding override > explicit user preference > kind default (CCL for CEDEARs, MEP for everything else).
func ResolveFXRateType(inst model.Instrument, pref model.ArsFxRatePreference) model.FXRateType {
	if inst.FxRate != nil {
		return *inst.FxRate
	}
	if pref != "" && pref != model.ArsFxRateAuto {
		if parsed, err := model.ParseFXRateType(string(pref)); err == nil {
			return parsed
		}
	}
	if inst.Kind == model.AssetKindCEDEAR {
		return model.FXRateCCL
	}
	return model.FXRateMEP
}

// QuoteToUsd converts a Quote into a USD unit price (using fx when the quote is denominated in ARS).
func QuoteToUsd(
	quote model.Quote,
	currencyOverride string,
	fx model.FXRates,
	rateType model.FXRateType,
) (unitUsd decimal.Decimal, quoteCcy string, fxUsed *model.FXRateType, fxVal *decimal.Decimal, ok bool) {
	quoteCcy = quote.Currency
	if currencyOverride != "" {
		quoteCcy = currencyOverride
	}
	if quoteCcy == "" {
		quoteCcy = model.CurrencyUSD
	}
	if quote.Price.IsNegative() {
		return decimal.Zero, quoteCcy, nil, nil, false
	}
	if quoteCcy == model.CurrencyUSD {
		return quote.Price, model.CurrencyUSD, nil, nil, true
	}
	if quoteCcy == model.CurrencyARS {
		rate, found := fx.RateFor(rateType)
		if !found || !rate.IsPositive() {
			return decimal.Zero, model.CurrencyARS, nil, nil, false
		}
		used := rateType
		val := rate
		return quote.Price.DivRound(rate, 8), model.CurrencyARS, &used, &val, true
	}
	return decimal.Zero, quoteCcy, nil, nil, false
}

// ValuateHolding computes a MARKET holding's live USD value from its quantity, quote, and FX rates.
// Manual holdings are returned untouched. When a MARKET holding's live quote or required FX rate is
// unavailable, its stored Value is preserved and LiveQuote is marked stale so reads never fail.
func ValuateHolding(
	h model.Holding,
	quote *model.Quote,
	fx model.FXRates,
	pref model.ArsFxRatePreference,
	now time.Time,
) (model.Holding, bool) {
	if !h.IsMarketPriced() {
		return h, false
	}

	inst := *h.Instrument
	qty := *h.Quantity
	unit := inst.PricingUnit
	if unit <= 0 {
		unit = inst.Kind.DefaultPricingUnit()
	}

	// FX positions: USD is 1:1, ARS divides by the chosen Argentine dollar rate, USD_* holds USD directly.
	if inst.Kind == model.AssetKindFX {
		sym := strings.ToUpper(inst.Symbol)
		switch {
		case sym == model.CurrencyUSD || strings.HasPrefix(sym, "USD_"):
			total, err := model.NewMoney(qty)
			if err != nil {
				return staleHolding(h, now), false
			}
			h.Value = total
			h.LiveQuote = &model.HoldingQuote{
				UnitPrice:     oneDecimal,
				QuoteCurrency: model.CurrencyUSD,
				UnitPriceUsd:  oneDecimal,
				Source:        "fixed",
				QuotedAt:      now,
				Stale:         false,
			}
			return h, true
		case sym == model.CurrencyARS:
			rateType := ResolveFXRateType(inst, pref)
			rate, found := fx.RateFor(rateType)
			if !found || !rate.IsPositive() {
				return staleHolding(h, now), false
			}
			unitUsd := oneDecimal.DivRound(rate, 8)
			total, err := model.NewMoney(qty.Div(rate))
			if err != nil {
				return staleHolding(h, now), false
			}
			used := rateType
			val := rate
			quotedAt := fx.UpdatedAt
			if quotedAt.IsZero() {
				quotedAt = now
			}
			h.Value = total
			h.LiveQuote = &model.HoldingQuote{
				UnitPrice:     oneDecimal,
				QuoteCurrency: model.CurrencyARS,
				UnitPriceUsd:  unitUsd,
				FxRateUsed:    &used,
				FxRateValue:   &val,
				Source:        fx.Source,
				QuotedAt:      quotedAt,
				Stale:         fx.Stale,
			}
			return h, true
		}
	}

	if quote == nil {
		return staleHolding(h, now), false
	}

	rateType := ResolveFXRateType(inst, pref)
	unitUsd, quoteCcy, fxUsed, fxVal, ok := QuoteToUsd(*quote, inst.QuoteCurrency, fx, rateType)
	if !ok {
		return staleHolding(h, now), false
	}

	// BYMA bonds, ONs, and notes quote per 100 nominal units; equities/CEDEARs/crypto quote per 1 unit.
	divisor := oneDecimal
	if unit == 100 {
		divisor = hundredDecimal
	}
	totalUsd := qty.Div(divisor).Mul(unitUsd)
	moneyVal, err := model.NewMoney(totalUsd)
	if err != nil {
		return staleHolding(h, now), false
	}

	stale := quote.Stale || (quoteCcy == model.CurrencyARS && fx.Stale)
	h.Value = moneyVal
	h.LiveQuote = &model.HoldingQuote{
		UnitPrice:     quote.Price,
		QuoteCurrency: quoteCcy,
		UnitPriceUsd:  unitUsd,
		FxRateUsed:    fxUsed,
		FxRateValue:   fxVal,
		ChangePct:     quote.ChangePct,
		Source:        quote.Source,
		QuotedAt:      quote.QuotedAt,
		Stale:         stale,
	}
	return h, true
}

func staleHolding(h model.Holding, now time.Time) model.Holding {
	h.LiveQuote = &model.HoldingQuote{
		Source:   "stored_fallback",
		QuotedAt: h.UpdatedAt,
		Stale:    true,
	}
	if h.LiveQuote.QuotedAt.IsZero() {
		h.LiveQuote.QuotedAt = now
	}
	return h
}
