package model

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// PricingMode controls whether a holding's USD value is entered manually or computed live from market data.
type PricingMode string

const (
	PricingModeManual PricingMode = "MANUAL"
	PricingModeMarket PricingMode = "MARKET"
)

// AssetKind identifies the market/asset class used to resolve live quotes for a MARKET holding.
type AssetKind string

const (
	AssetKindCrypto   AssetKind = "CRYPTO"
	AssetKindStock    AssetKind = "STOCK"
	AssetKindCEDEAR   AssetKind = "CEDEAR"
	AssetKindArgON    AssetKind = "ARG_ON"
	AssetKindArgBond  AssetKind = "ARG_BOND"
	AssetKindArgNote  AssetKind = "ARG_NOTE"
	AssetKindArgStock AssetKind = "ARG_STOCK"
	AssetKindFX       AssetKind = "FX"
)

// AssetKinds lists every supported live-priced asset kind.
var AssetKinds = []AssetKind{
	AssetKindCrypto,
	AssetKindStock,
	AssetKindCEDEAR,
	AssetKindArgON,
	AssetKindArgBond,
	AssetKindArgNote,
	AssetKindArgStock,
	AssetKindFX,
}

// FXRateType is the Argentine USD/ARS exchange rate used to convert ARS-denominated assets to USD.
type FXRateType string

const (
	FXRateMEP     FXRateType = "MEP"
	FXRateCCL     FXRateType = "CCL"
	FXRateBlue    FXRateType = "BLUE"
	FXRateOficial FXRateType = "OFICIAL"
	FXRateCripto  FXRateType = "CRIPTO"
)

// FXRateTypes lists every selectable ARS->USD rate.
var FXRateTypes = []FXRateType{
	FXRateMEP,
	FXRateCCL,
	FXRateBlue,
	FXRateOficial,
	FXRateCripto,
}

// ArsFxRatePreference is the user's preferred ARS->USD rate (AUTO picks CCL for CEDEARs and MEP for the rest).
type ArsFxRatePreference string

const (
	ArsFxRateAuto    ArsFxRatePreference = "AUTO"
	ArsFxRateMEP     ArsFxRatePreference = "MEP"
	ArsFxRateCCL     ArsFxRatePreference = "CCL"
	ArsFxRateBlue    ArsFxRatePreference = "BLUE"
	ArsFxRateOficial ArsFxRatePreference = "OFICIAL"
	ArsFxRateCripto  ArsFxRatePreference = "CRIPTO"
)

// ArsFxRatePreferences lists every value allowed for Preferences.ArsFxRate.
var ArsFxRatePreferences = []ArsFxRatePreference{
	ArsFxRateAuto,
	ArsFxRateMEP,
	ArsFxRateCCL,
	ArsFxRateBlue,
	ArsFxRateOficial,
	ArsFxRateCripto,
}

// Supported quote currencies.
const (
	CurrencyUSD = "USD"
	CurrencyARS = "ARS"
)

const (
	MaxSymbolLength  = 24
	maxQuantityInt   = 1_000_000_000_000_000
	quantityMaxScale = 8
)

var (
	MaxQuantity = decimal.NewFromInt(maxQuantityInt)

	ErrUnknownPricingMode   = errors.New("pricingMode must be one of MANUAL, MARKET")
	ErrUnknownAssetKind     = fmt.Errorf("instrument.kind must be one of %s", joined(AssetKinds))
	ErrUnknownFXRateType    = fmt.Errorf("fxRate must be one of %s", joined(FXRateTypes))
	ErrUnknownArsFxRatePref = fmt.Errorf("arsFxRate must be one of %s", joined(ArsFxRatePreferences))
	ErrInvalidSymbol        = errors.New("instrument.symbol must be 1 to 24 characters (A-Z, 0-9, '.', '-', '_', '=')")
	ErrInvalidQuoteCurrency = errors.New("instrument.quoteCurrency must be USD or ARS")
	ErrInvalidPricingUnit   = errors.New("instrument.pricingUnit must be 1 or 100")
	ErrInvalidQuantity      = fmt.Errorf("quantity must be a finite number between 0 and %d", maxQuantityInt)
	ErrInstrumentRequired   = errors.New("instrument is required when pricingMode is MARKET")
	ErrQuantityRequired     = errors.New("quantity is required when pricingMode is MARKET")
	ErrInvalidInstrumentKey = errors.New("symbol must be formatted as KIND:TICKER (for example CRYPTO:BTC)")
)

// ParsePricingMode reads a pricing mode (blank defaults to MANUAL).
func ParsePricingMode(raw string) (PricingMode, error) {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if trimmed == "" {
		return PricingModeManual, nil
	}
	switch mode := PricingMode(trimmed); mode {
	case PricingModeManual, PricingModeMarket:
		return mode, nil
	}
	return "", fmt.Errorf("%w (got %q)", ErrUnknownPricingMode, raw)
}

// ParseAssetKind reads an asset kind case-insensitively.
func ParseAssetKind(raw string) (AssetKind, error) {
	kind := AssetKind(strings.ToUpper(strings.TrimSpace(raw)))
	if slices.Contains(AssetKinds, kind) {
		return kind, nil
	}
	return "", fmt.Errorf("%w (got %q)", ErrUnknownAssetKind, raw)
}

// DefaultPricingUnit is how many nominal units a quoted price represents (100 for Argentine bonds/ONs/notes).
func (k AssetKind) DefaultPricingUnit() int {
	switch k {
	case AssetKindArgON, AssetKindArgBond, AssetKindArgNote:
		return 100
	default:
		return 1
	}
}

// IsBYMA reports whether this kind trades on Bolsas y Mercados Argentinos.
func (k AssetKind) IsBYMA() bool {
	switch k {
	case AssetKindCEDEAR, AssetKindArgON, AssetKindArgBond, AssetKindArgNote, AssetKindArgStock:
		return true
	default:
		return false
	}
}

// ParseFXRateType reads an ARS->USD rate type case-insensitively.
func ParseFXRateType(raw string) (FXRateType, error) {
	rate := FXRateType(strings.ToUpper(strings.TrimSpace(raw)))
	if slices.Contains(FXRateTypes, rate) {
		return rate, nil
	}
	return "", fmt.Errorf("%w (got %q)", ErrUnknownFXRateType, raw)
}

// ParseArsFxRatePreference reads the user's ARS->USD conversion preference.
func ParseArsFxRatePreference(raw string) (ArsFxRatePreference, error) {
	pref := ArsFxRatePreference(strings.ToUpper(strings.TrimSpace(raw)))
	if slices.Contains(ArsFxRatePreferences, pref) {
		return pref, nil
	}
	return "", fmt.Errorf("%w (got %q)", ErrUnknownArsFxRatePref, raw)
}

// NormalizeSymbol trims and uppercases a market ticker and validates its character set.
func NormalizeSymbol(raw string) (string, error) {
	sym := strings.ToUpper(strings.TrimSpace(raw))
	if len(sym) == 0 || len(sym) > MaxSymbolLength {
		return "", ErrInvalidSymbol
	}
	for _, r := range sym {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == '=' {
			continue
		}
		return "", ErrInvalidSymbol
	}
	return sym, nil
}

// ParseQuoteCurrency reads an optional quote currency ("" means infer from provider/ticker).
func ParseQuoteCurrency(raw string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if c == "" || c == CurrencyUSD || c == CurrencyARS {
		return c, nil
	}
	return "", fmt.Errorf("%w (got %q)", ErrInvalidQuoteCurrency, raw)
}

// NewQuantity validates a holding unit count (non-negative, up to 8 decimals).
func NewQuantity(d decimal.Decimal) (decimal.Decimal, error) {
	if d.IsNegative() || d.GreaterThan(MaxQuantity) {
		return decimal.Zero, ErrInvalidQuantity
	}
	return d.Round(quantityMaxScale), nil
}

// NewQuantityFromFloat validates a float64 holding unit count.
func NewQuantityFromFloat(v float64) (decimal.Decimal, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return decimal.Zero, ErrInvalidQuantity
	}
	return NewQuantity(decimal.NewFromFloat(v))
}

// InstrumentKey uniquely identifies a market instrument for caching and provider routing.
type InstrumentKey struct {
	Kind   AssetKind
	Symbol string
}

// String returns the canonical "KIND:SYMBOL" representation.
func (k InstrumentKey) String() string {
	return string(k.Kind) + ":" + k.Symbol
}

// ParseInstrumentKey parses a "KIND:SYMBOL" string (for example "CRYPTO:BTC", "CEDEAR:AAPL").
func ParseInstrumentKey(raw string) (InstrumentKey, error) {
	kindStr, symStr, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok {
		return InstrumentKey{}, fmt.Errorf("%w (got %q)", ErrInvalidInstrumentKey, raw)
	}
	kind, err := ParseAssetKind(kindStr)
	if err != nil {
		return InstrumentKey{}, err
	}
	sym, err := NormalizeSymbol(symStr)
	if err != nil {
		return InstrumentKey{}, err
	}
	return InstrumentKey{Kind: kind, Symbol: sym}, nil
}

// Instrument describes the market asset tracked by a MARKET holding.
type Instrument struct {
	Kind          AssetKind
	Symbol        string
	QuoteCurrency string      // optional override ("USD" or "ARS"); empty means infer from provider
	PricingUnit   int         // 1 (default for stocks/crypto/CEDEARs) or 100 (default for ARG_ON/ARG_BOND/ARG_NOTE)
	FxRate        *FXRateType // optional per-holding override for ARS->USD conversion
}

// NewInstrument constructs and validates an Instrument. Zero pricingUnit uses Kind.DefaultPricingUnit().
func NewInstrument(kind AssetKind, symbol, quoteCurrency string, pricingUnit int, fxRate *FXRateType) (Instrument, error) {
	k, err := ParseAssetKind(string(kind))
	if err != nil {
		return Instrument{}, err
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return Instrument{}, err
	}
	ccy, err := ParseQuoteCurrency(quoteCurrency)
	if err != nil {
		return Instrument{}, err
	}
	if pricingUnit == 0 {
		pricingUnit = k.DefaultPricingUnit()
	}
	if pricingUnit != 1 && pricingUnit != 100 {
		return Instrument{}, ErrInvalidPricingUnit
	}
	var rateCopy *FXRateType
	if fxRate != nil && strings.TrimSpace(string(*fxRate)) != "" {
		parsed, err := ParseFXRateType(string(*fxRate))
		if err != nil {
			return Instrument{}, err
		}
		rateCopy = &parsed
	}
	return Instrument{
		Kind:          k,
		Symbol:        sym,
		QuoteCurrency: ccy,
		PricingUnit:   pricingUnit,
		FxRate:        rateCopy,
	}, nil
}

// Key returns the cache/routing key for this instrument.
func (i Instrument) Key() InstrumentKey {
	return InstrumentKey{Kind: i.Kind, Symbol: i.Symbol}
}

// SameInstrument reports whether two optional instruments represent the exact same configuration.
func SameInstrument(a, b *Instrument) bool {
	if a == nil || b == nil {
		return a == b
	}
	sameFx := (a.FxRate == nil && b.FxRate == nil) || (a.FxRate != nil && b.FxRate != nil && *a.FxRate == *b.FxRate)
	return a.Kind == b.Kind && a.Symbol == b.Symbol && a.QuoteCurrency == b.QuoteCurrency &&
		a.PricingUnit == b.PricingUnit && sameFx
}

// SameQuantity reports whether two optional quantities are equal.
func SameQuantity(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// Quote is a single market price observation for an InstrumentKey.
type Quote struct {
	Key       InstrumentKey
	Price     decimal.Decimal
	Currency  string // "USD" or "ARS"
	ChangePct *decimal.Decimal
	Source    string
	QuotedAt  time.Time
	Stale     bool
}

// FXRateQuote is one Argentine dollar rate (in ARS per 1 USD).
type FXRateQuote struct {
	Buy       decimal.Decimal
	Sell      decimal.Decimal
	Mid       decimal.Decimal
	UpdatedAt time.Time
	Source    string
}

// Effective returns the best usable conversion rate (Sell if positive, else Mid, else Buy).
func (r FXRateQuote) Effective() decimal.Decimal {
	if r.Sell.IsPositive() {
		return r.Sell
	}
	if r.Mid.IsPositive() {
		return r.Mid
	}
	return r.Buy
}

// FXRates holds the full set of Argentine USD/ARS exchange rates.
type FXRates struct {
	Blue      *FXRateQuote
	Mep       *FXRateQuote
	Ccl       *FXRateQuote
	Oficial   *FXRateQuote
	Cripto    *FXRateQuote
	Mayorista *FXRateQuote
	Tarjeta   *FXRateQuote
	UpdatedAt time.Time
	Source    string
	Stale     bool
}

// RateFor returns the ARS per 1 USD conversion rate for the requested FXRateType.
// If the requested rate is absent, it does not silently guess another rate.
func (f FXRates) RateFor(rateType FXRateType) (decimal.Decimal, bool) {
	var q *FXRateQuote
	switch rateType {
	case FXRateBlue:
		q = f.Blue
	case FXRateMEP:
		q = f.Mep
	case FXRateCCL:
		q = f.Ccl
	case FXRateOficial:
		q = f.Oficial
	case FXRateCripto:
		q = f.Cripto
	}
	if q == nil {
		return decimal.Zero, false
	}
	eff := q.Effective()
	return eff, eff.IsPositive()
}

// QuoteForSymbol resolves pseudo-FX tickers (USD_BLUE, USD_MEP, USD_CCL, USD_OFICIAL, USD_CRIPTO,
// USD_MAYORISTA, USD_TARJETA) to their ARS rate quote.
func (f FXRates) QuoteForSymbol(symbol string) (*FXRateQuote, bool) {
	var q *FXRateQuote
	switch strings.ToUpper(strings.TrimSpace(symbol)) {
	case "USD_BLUE", "BLUE":
		q = f.Blue
	case "USD_MEP", "MEP", "BOLSA":
		q = f.Mep
	case "USD_CCL", "CCL":
		q = f.Ccl
	case "USD_OFICIAL", "OFICIAL":
		q = f.Oficial
	case "USD_CRIPTO", "CRIPTO":
		q = f.Cripto
	case "USD_MAYORISTA", "MAYORISTA":
		q = f.Mayorista
	case "USD_TARJETA", "TARJETA":
		q = f.Tarjeta
	}
	if q == nil || !q.Effective().IsPositive() {
		return nil, false
	}
	return q, true
}

// HoldingQuote is the transient live valuation breakdown attached to a MARKET holding on read.
type HoldingQuote struct {
	UnitPrice     decimal.Decimal
	QuoteCurrency string
	UnitPriceUsd  decimal.Decimal
	FxRateUsed    *FXRateType
	FxRateValue   *decimal.Decimal
	ChangePct     *decimal.Decimal
	Source        string
	QuotedAt      time.Time
	Stale         bool
}
