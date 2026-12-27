package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type SearchNewsInput struct {
	Query     string   `json:"query" jsonschema:"Search query (asset name, ticker, or topic, 1-120 characters)."`
	Limit     int      `json:"limit,omitempty" jsonschema:"Maximum number of deduplicated articles to return (1-100, default 25)."`
	Providers []string `json:"providers,omitempty" jsonschema:"Optional source selection. Defaults to ['google_news'] (fast, keyless, real-time). Pass ['all'] to expand across every configured source, or pick any subset of: google_news, google_news_ar, yahoo_finance, gdelt, guardian, finnhub, marketaux, alphavantage, gnews, alpaca."`
	Refresh   bool     `json:"refresh,omitempty" jsonschema:"When true, bypass the short cache (subject to a 15s cooldown)."`
}

type GetPortfolioNewsInput struct {
	Limit     int      `json:"limit,omitempty" jsonschema:"Maximum number of deduplicated articles to return (1-100, default 25)."`
	MaxAssets int      `json:"maxAssets,omitempty" jsonschema:"Maximum number of top portfolio holdings (by USD value) to query (1-10, default 5)."`
	Providers []string `json:"providers,omitempty" jsonschema:"Optional source selection. Defaults to ['google_news'] (fast, keyless, real-time). Pass ['all'] to expand across every configured source, or pick any subset of: google_news, google_news_ar, yahoo_finance, gdelt, guardian, finnhub, marketaux, alphavantage, gnews, alpaca."`
	Refresh   bool     `json:"refresh,omitempty" jsonschema:"When true, bypass the short cache (subject to a 15s cooldown)."`
}

func registerNewsTools(server *sdkmcp.Server, deps Dependencies) {
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "search_news",
		Description: "Use ONLY when the user explicitly asks for news or recent developments about a specific asset, ticker, or topic. Defaults to Google News RSS (fast, keyless). Pass providers=['all'] or specific sources (e.g. google_news_ar, yahoo_finance, finnhub, marketaux, alphavantage, gnews, guardian, gdelt, alpaca) when the user asks to broaden the search.",
		Annotations: readOnlyTool("Search Asset News"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in SearchNewsInput) (*sdkmcp.CallToolResult, dto.NewsResponse, error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, dto.NewsResponse{}, err
		}
		providers := toNewsProviders(in.Providers)
		res, err := deps.News.SearchNews(ctx, inbound.NewsSearchParams{
			Query:     in.Query,
			Limit:     in.Limit,
			Providers: providers,
			Refresh:   in.Refresh,
		})
		if err != nil {
			return nil, dto.NewsResponse{}, toolError(ctx, err)
		}
		return nil, toMCPNewsResponse(res), nil
	})

	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "get_portfolio_news",
		Description: "Use ONLY when the user explicitly asks for news related to their portfolio or held assets. Derives queries from the user's top MARKET and MANUAL holdings by USD value. Defaults to Google News RSS (fast, keyless); pass providers=['all'] or specific sources (e.g. google_news_ar, yahoo_finance, finnhub, guardian, gdelt, etc.) when the user wants broader coverage.",
		Annotations: readOnlyTool("Get Portfolio News"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in GetPortfolioNewsInput) (*sdkmcp.CallToolResult, dto.NewsResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.NewsResponse{}, err
		}
		providers := toNewsProviders(in.Providers)
		res, err := deps.News.GetPortfolioNews(ctx, inbound.PortfolioNewsParams{
			UserId:    userId,
			Limit:     in.Limit,
			MaxAssets: in.MaxAssets,
			Providers: providers,
			Refresh:   in.Refresh,
		})
		if err != nil {
			return nil, dto.NewsResponse{}, toolError(ctx, err)
		}
		return nil, toMCPNewsResponse(res), nil
	})
}

func toNewsProviders(raw []string) []model.NewsProvider {
	if len(raw) == 0 {
		return nil
	}
	out := make([]model.NewsProvider, 0, len(raw))
	for _, s := range raw {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, model.NewsProvider(trimmed))
		}
	}
	return out
}

func toMCPNewsResponse(res inbound.NewsResult) dto.NewsResponse {
	articles := make([]dto.NewsArticleDTO, len(res.Articles))
	for i, a := range res.Articles {
		var updatedAt *string
		if a.UpdatedAt != nil && !a.UpdatedAt.IsZero() {
			s := a.UpdatedAt.UTC().Format(time.RFC3339)
			updatedAt = &s
		}
		var preview *string
		if a.ContentPreview != nil {
			s := *a.ContentPreview
			preview = &s
		}
		pubAt := ""
		if !a.PublishedAt.IsZero() {
			pubAt = a.PublishedAt.UTC().Format(time.RFC3339)
		}
		articles[i] = dto.NewsArticleDTO{
			Title:          a.Title,
			SourceName:     a.SourceName,
			URL:            a.URL,
			PublishedAt:    pubAt,
			UpdatedAt:      updatedAt,
			Provider:       string(a.Provider),
			ContentPreview: preview,
		}
	}

	queries := make([]dto.AssetNewsQueryDTO, len(res.Queries))
	for i, q := range res.Queries {
		queries[i] = dto.AssetNewsQueryDTO{
			Query:         q.Query,
			HoldingName:   q.HoldingName,
			InstrumentKey: q.InstrumentKey,
		}
	}

	statuses := make([]dto.NewsProviderStatusDTO, len(res.Providers))
	for i, st := range res.Providers {
		statuses[i] = dto.NewsProviderStatusDTO{
			Provider: string(st.Provider),
			Status:   st.Status,
			Count:    st.Count,
			Error:    st.Error,
		}
	}

	return dto.NewsResponse{
		Articles:  articles,
		Queries:   queries,
		Providers: statuses,
		FetchedAt: res.FetchedAt.UTC(),
	}
}
