package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type GetFXRatesInput struct {
	Refresh bool `json:"refresh,omitempty" jsonschema:"When true, bypass the short cache (subject to a 5s cooldown) and fetch fresh Argentine dollar rates."`
}

type GetMarketQuotesInput struct {
	Symbols []string `json:"symbols" jsonschema:"List of KIND:TICKER symbols (e.g. CRYPTO:BTC, CEDEAR:AAPL, ARG_ON:AEC3D, STOCK:NVDA, FX:USD_BLUE)."`
	FxRate  string   `json:"fxRate,omitempty" jsonschema:"Optional ARS->USD rate override (MEP, CCL, BLUE, OFICIAL, CRIPTO)."`
	Refresh bool     `json:"refresh,omitempty" jsonschema:"When true, bypass cache (subject to a 5s cooldown)."`
}

type GetPortfolioQuotesInput struct {
	Refresh bool `json:"refresh,omitempty" jsonschema:"When true, bypass cache (subject to a 5s cooldown)."`
}

func registerMarketTools(server *sdkmcp.Server, deps Dependencies) {
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "get_fx_rates",
		Description: "Get current Argentine USD/ARS exchange rates (Blue, MEP, CCL, Oficial, Cripto, Mayorista, Tarjeta).",
		Annotations: readOnlyTool("Get Argentine FX Rates"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in GetFXRatesInput) (*sdkmcp.CallToolResult, dto.FXRatesResponse, error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, dto.FXRatesResponse{}, err
		}
		rates, err := deps.Market.GetFXRates(ctx, in.Refresh)
		if err != nil {
			return nil, dto.FXRatesResponse{}, toolError(ctx, err)
		}
		return nil, toMCPFXRatesResponse(rates), nil
	})

	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "get_market_quotes",
		Description: "Get near-real-time quotes for specific market instruments (CRYPTO, STOCK, CEDEAR, ARG_ON, ARG_BOND, ARG_NOTE, ARG_STOCK, FX).",
		Annotations: readOnlyTool("Get Market Quotes"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in GetMarketQuotesInput) (*sdkmcp.CallToolResult, dto.MarketQuotesResponse, error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, dto.MarketQuotesResponse{}, err
		}
		if len(in.Symbols) == 0 {
			return nil, dto.MarketQuotesResponse{}, toolError(ctx, appErrors.NewValidationErrors([]appErrors.ValidationError{
				{Field: "symbols", Message: "symbols must contain at least one KIND:TICKER"},
			}))
		}
		if len(in.Symbols) > 100 {
			return nil, dto.MarketQuotesResponse{}, toolError(ctx, appErrors.NewValidationErrors([]appErrors.ValidationError{
				{Field: "symbols", Message: "symbols can't have more than 100 entries"},
			}))
		}
		keys := make([]model.InstrumentKey, 0, len(in.Symbols))
		for _, raw := range in.Symbols {
			k, err := model.ParseInstrumentKey(raw)
			if err != nil {
				return nil, dto.MarketQuotesResponse{}, toolError(ctx, err)
			}
			keys = append(keys, k)
		}
		var fxOverride *model.FXRateType
		if strings.TrimSpace(in.FxRate) != "" {
			parsed, err := model.ParseFXRateType(in.FxRate)
			if err != nil {
				return nil, dto.MarketQuotesResponse{}, toolError(ctx, err)
			}
			fxOverride = &parsed
		}
		res, err := deps.Market.GetQuotes(ctx, keys, fxOverride, in.Refresh)
		if err != nil {
			return nil, dto.MarketQuotesResponse{}, toolError(ctx, err)
		}
		out := dto.MarketQuotesResponse{
			Quotes:      toMCPResolvedQuotes(res.Quotes),
			Missing:     toMCPKeyStrings(res.Missing),
			EvaluatedAt: res.EvaluatedAt,
		}
		if res.FXRates != nil {
			fx := toMCPFXRatesResponse(*res.FXRates)
			out.FXRates = &fx
		}
		return nil, out, nil
	})

	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "get_portfolio_quotes",
		Description: "Get near-real-time quotes strictly for the market-priced instruments currently held in the user's portfolio, plus Argentine FX rates.",
		Annotations: readOnlyTool("Get Portfolio Quotes"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in GetPortfolioQuotesInput) (*sdkmcp.CallToolResult, dto.PortfolioQuotesResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.PortfolioQuotesResponse{}, err
		}
		res, err := deps.Market.GetPortfolioQuotes(ctx, userId, in.Refresh)
		if err != nil {
			return nil, dto.PortfolioQuotesResponse{}, toolError(ctx, err)
		}
		return nil, dto.PortfolioQuotesResponse{
			Quotes:      toMCPResolvedQuotes(res.Quotes),
			Missing:     toMCPKeyStrings(res.Missing),
			FXRates:     toMCPFXRatesResponse(res.FXRates),
			EvaluatedAt: res.EvaluatedAt,
		}, nil
	})
}

func toMCPFXQuote(q *model.FXRateQuote) *dto.FXRateQuoteDTO {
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

func toMCPFXRatesResponse(r model.FXRates) dto.FXRatesResponse {
	return dto.FXRatesResponse{
		Blue:      toMCPFXQuote(r.Blue),
		Mep:       toMCPFXQuote(r.Mep),
		Ccl:       toMCPFXQuote(r.Ccl),
		Oficial:   toMCPFXQuote(r.Oficial),
		Cripto:    toMCPFXQuote(r.Cripto),
		Mayorista: toMCPFXQuote(r.Mayorista),
		Tarjeta:   toMCPFXQuote(r.Tarjeta),
		UpdatedAt: r.UpdatedAt,
		Source:    r.Source,
		Stale:     r.Stale,
	}
}

func toMCPResolvedQuotes(items []inbound.ResolvedQuote) []dto.ResolvedQuoteDTO {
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
			s := fmt.Sprint(*item.FxRateUsed)
			row.FxRateUsed = &s
		}
		out[i] = row
	}
	return out
}

func toMCPKeyStrings(keys []model.InstrumentKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.String()
	}
	return out
}
