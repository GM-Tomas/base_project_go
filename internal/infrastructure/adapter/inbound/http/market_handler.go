package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	"github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
)

const maxMarketQuotesPerRequest = 100

type MarketHandler struct {
	marketUseCase inbound.MarketUseCase
}

func NewMarketHandler(marketUseCase inbound.MarketUseCase) *MarketHandler {
	return &MarketHandler{marketUseCase: marketUseCase}
}

// GetFXRates is GET /api/v1/market/fx[?refresh=true].
func (h *MarketHandler) GetFXRates(w http.ResponseWriter, r *http.Request) {
	if _, err := middleware.GetUserFromContext(r.Context()); err != nil {
		middleware.WriteUnauthorized(w, r, "")
		return
	}
	forceRefresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "true")
	rates, err := h.marketUseCase.GetFXRates(r.Context(), forceRefresh)
	if err != nil {
		middleware.HandleError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(toFXRatesResponse(rates))
}

// GetQuotes is GET /api/v1/market/quotes?symbols=CRYPTO:BTC,CEDEAR:AAPL,ARG_ON:AEC3D[&fx=MEP][&refresh=true].
func (h *MarketHandler) GetQuotes(w http.ResponseWriter, r *http.Request) {
	if _, err := middleware.GetUserFromContext(r.Context()); err != nil {
		middleware.WriteUnauthorized(w, r, "")
		return
	}
	rawSymbols := strings.TrimSpace(r.URL.Query().Get("symbols"))
	if rawSymbols == "" {
		middleware.HandleError(w, r, errors.NewValidationErrors([]errors.ValidationError{
			{Field: "symbols", Message: "symbols is required (comma-separated KIND:TICKER list, e.g. CRYPTO:BTC,CEDEAR:AAPL)"},
		}))
		return
	}

	parts := strings.Split(rawSymbols, ",")
	if len(parts) > maxMarketQuotesPerRequest {
		middleware.HandleError(w, r, errors.NewValidationErrors([]errors.ValidationError{
			{Field: "symbols", Message: fmt.Sprintf("symbols can't have more than %d entries", maxMarketQuotesPerRequest)},
		}))
		return
	}

	var (
		keys      = make([]model.InstrumentKey, 0, len(parts))
		valErrors []errors.ValidationError
	)
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		k, err := model.ParseInstrumentKey(trimmed)
		if err != nil {
			valErrors = append(valErrors, errors.ValidationError{Field: "symbols", Message: err.Error()})
			continue
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 && len(valErrors) == 0 {
		valErrors = append(valErrors, errors.ValidationError{Field: "symbols", Message: "symbols must contain at least one KIND:TICKER"})
	}

	var fxOverride *model.FXRateType
	if rawFX := strings.TrimSpace(r.URL.Query().Get("fx")); rawFX != "" {
		parsed, err := model.ParseFXRateType(rawFX)
		if err != nil {
			valErrors = append(valErrors, errors.ValidationError{Field: "fx", Message: err.Error()})
		} else {
			fxOverride = &parsed
		}
	}
	if len(valErrors) > 0 {
		middleware.HandleError(w, r, errors.NewValidationErrors(valErrors))
		return
	}

	forceRefresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "true")
	res, err := h.marketUseCase.GetQuotes(r.Context(), keys, fxOverride, forceRefresh)
	if err != nil {
		middleware.HandleError(w, r, err)
		return
	}

	payload := dto.MarketQuotesResponse{
		Quotes:      toResolvedQuoteDTOs(res.Quotes),
		Missing:     instrumentKeyStrings(res.Missing),
		EvaluatedAt: res.EvaluatedAt,
	}
	if res.FXRates != nil {
		fxDTO := toFXRatesResponse(*res.FXRates)
		payload.FXRates = &fxDTO
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

// GetPortfolioQuotes is GET /api/v1/market/portfolio-quotes[?refresh=true]: quotes strictly for the
// MARKET holdings owned by the authenticated user plus current Argentine FX rates.
func (h *MarketHandler) GetPortfolioQuotes(w http.ResponseWriter, r *http.Request) {
	userId, err := middleware.GetUserFromContext(r.Context())
	if err != nil {
		middleware.WriteUnauthorized(w, r, "")
		return
	}
	forceRefresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "true")
	res, err := h.marketUseCase.GetPortfolioQuotes(r.Context(), userId, forceRefresh)
	if err != nil {
		middleware.HandleError(w, r, err)
		return
	}

	payload := dto.PortfolioQuotesResponse{
		Quotes:      toResolvedQuoteDTOs(res.Quotes),
		Missing:     instrumentKeyStrings(res.Missing),
		FXRates:     toFXRatesResponse(res.FXRates),
		EvaluatedAt: res.EvaluatedAt,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

func toFXRateQuoteDTO(q *model.FXRateQuote) *dto.FXRateQuoteDTO {
	if q == nil {
		return nil
	}
	return &dto.FXRateQuoteDTO{
		Buy:       q.Buy.InexactFloat64(),
		Sell:      q.Sell.InexactFloat64(),
		Mid:       q.Mid.InexactFloat64(),
		UpdatedAt: q.UpdatedAt,
		Source:    q.Source,
	}
}

func toFXRatesResponse(r model.FXRates) dto.FXRatesResponse {
	return dto.FXRatesResponse{
		Blue:      toFXRateQuoteDTO(r.Blue),
		Mep:       toFXRateQuoteDTO(r.Mep),
		Ccl:       toFXRateQuoteDTO(r.Ccl),
		Oficial:   toFXRateQuoteDTO(r.Oficial),
		Cripto:    toFXRateQuoteDTO(r.Cripto),
		Mayorista: toFXRateQuoteDTO(r.Mayorista),
		Tarjeta:   toFXRateQuoteDTO(r.Tarjeta),
		UpdatedAt: r.UpdatedAt,
		Source:    r.Source,
		Stale:     r.Stale,
	}
}

func toResolvedQuoteDTOs(items []inbound.ResolvedQuote) []dto.ResolvedQuoteDTO {
	out := make([]dto.ResolvedQuoteDTO, len(items))
	for i, item := range items {
		row := dto.ResolvedQuoteDTO{
			Key:         item.Key.String(),
			Kind:        string(item.Key.Kind),
			Symbol:      item.Key.Symbol,
			Price:       item.Price.InexactFloat64(),
			Currency:    item.Currency,
			PriceUsd:    optionalFloat(item.PriceUsd),
			FxRateValue: optionalFloat(item.FxRateValue),
			ChangePct:   optionalFloat(item.ChangePct),
			Source:      item.Source,
			QuotedAt:    item.QuotedAt,
			Stale:       item.Stale,
		}
		if item.FxRateUsed != nil {
			s := string(*item.FxRateUsed)
			row.FxRateUsed = &s
		}
		out[i] = row
	}
	return out
}

func instrumentKeyStrings(keys []model.InstrumentKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.String()
	}
	return out
}
