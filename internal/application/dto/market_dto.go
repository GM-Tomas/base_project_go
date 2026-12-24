package dto

import "time"

// InstrumentDTO identifies a live-priced market instrument on a MARKET holding.
type InstrumentDTO struct {
	Kind          string  `json:"kind"`
	Symbol        string  `json:"symbol"`
	QuoteCurrency string  `json:"quoteCurrency,omitempty"`
	PricingUnit   int     `json:"pricingUnit,omitempty"`
	FxRate        *string `json:"fxRate,omitempty"`
}

// HoldingQuoteDTO is the transient live valuation attached to a MARKET holding response.
type HoldingQuoteDTO struct {
	UnitPrice     float64   `json:"unitPrice"`
	QuoteCurrency string    `json:"quoteCurrency"`
	UnitPriceUsd  float64   `json:"unitPriceUsd"`
	FxRateUsed    *string   `json:"fxRateUsed,omitempty"`
	FxRateValue   *float64  `json:"fxRateValue,omitempty"`
	ChangePct     *float64  `json:"changePct,omitempty"`
	Source        string    `json:"source"`
	QuotedAt      time.Time `json:"quotedAt"`
	Stale         bool      `json:"stale"`
}

// FXRateQuoteDTO is one Argentine USD/ARS exchange rate entry.
type FXRateQuoteDTO struct {
	Buy       float64   `json:"buy"`
	Sell      float64   `json:"sell"`
	Mid       float64   `json:"mid"`
	UpdatedAt time.Time `json:"updatedAt"`
	Source    string    `json:"source"`
}

// FXRatesResponse is GET /api/v1/market/fx.
type FXRatesResponse struct {
	Blue      *FXRateQuoteDTO `json:"blue,omitempty"`
	Mep       *FXRateQuoteDTO `json:"mep,omitempty"`
	Ccl       *FXRateQuoteDTO `json:"ccl,omitempty"`
	Oficial   *FXRateQuoteDTO `json:"oficial,omitempty"`
	Cripto    *FXRateQuoteDTO `json:"cripto,omitempty"`
	Mayorista *FXRateQuoteDTO `json:"mayorista,omitempty"`
	Tarjeta   *FXRateQuoteDTO `json:"tarjeta,omitempty"`
	UpdatedAt time.Time       `json:"updatedAt"`
	Source    string          `json:"source"`
	Stale     bool            `json:"stale"`
}

// ResolvedQuoteDTO is one instrument's live or cached quote.
type ResolvedQuoteDTO struct {
	Key         string    `json:"key"`
	Kind        string    `json:"kind"`
	Symbol      string    `json:"symbol"`
	Price       float64   `json:"price"`
	Currency    string    `json:"currency"`
	PriceUsd    *float64  `json:"priceUsd,omitempty"`
	FxRateUsed  *string   `json:"fxRateUsed,omitempty"`
	FxRateValue *float64  `json:"fxRateValue,omitempty"`
	ChangePct   *float64  `json:"changePct,omitempty"`
	Source      string    `json:"source"`
	QuotedAt    time.Time `json:"quotedAt"`
	Stale       bool      `json:"stale"`
}

// MarketQuotesResponse is GET /api/v1/market/quotes.
type MarketQuotesResponse struct {
	Quotes      []ResolvedQuoteDTO `json:"quotes"`
	Missing     []string           `json:"missing"`
	FXRates     *FXRatesResponse   `json:"fxRates,omitempty"`
	EvaluatedAt time.Time          `json:"evaluatedAt"`
}

// PortfolioQuotesResponse is GET /api/v1/market/portfolio-quotes.
type PortfolioQuotesResponse struct {
	Quotes      []ResolvedQuoteDTO `json:"quotes"`
	Missing     []string           `json:"missing"`
	FXRates     FXRatesResponse    `json:"fxRates"`
	EvaluatedAt time.Time          `json:"evaluatedAt"`
}
