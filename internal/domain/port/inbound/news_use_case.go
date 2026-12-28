package inbound

import (
	"context"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
)

// NewsSearchParams configures a direct query against the news aggregation service.
type NewsSearchParams struct {
	Query     string
	Limit     int
	Providers []model.NewsProvider // empty = all configured providers
	Refresh   bool
}

// PortfolioNewsParams configures fetching news relevant to a user's current holdings.
type PortfolioNewsParams struct {
	UserId    model.UserId
	Limit     int
	MaxAssets int
	Providers []model.NewsProvider // empty = all configured providers
	Refresh   bool
}

// NewsResult contains deduplicated, newest-first normalized articles plus per-provider status.
type NewsResult struct {
	Articles  []model.NewsArticle
	Queries   []model.AssetNewsQuery
	Providers []model.NewsProviderStatus
	FetchedAt time.Time
}

// NewsUseCase retrieves normalized news related to search queries or a user's portfolio assets.
type NewsUseCase interface {
	SearchNews(ctx context.Context, params NewsSearchParams) (NewsResult, error)
	GetPortfolioNews(ctx context.Context, params PortfolioNewsParams) (NewsResult, error)
}
