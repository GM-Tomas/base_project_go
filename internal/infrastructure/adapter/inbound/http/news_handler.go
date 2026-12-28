package http

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	"github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
)

type NewsHandler struct {
	newsUseCase inbound.NewsUseCase
}

func NewNewsHandler(newsUseCase inbound.NewsUseCase) *NewsHandler {
	return &NewsHandler{newsUseCase: newsUseCase}
}

// SearchNews is GET /api/v1/news?q={query}[&limit=25][&providers=google_news,gdelt,guardian][&refresh=true].
func (h *NewsHandler) SearchNews(w http.ResponseWriter, r *http.Request) {
	if _, err := middleware.GetUserFromContext(r.Context()); err != nil {
		middleware.WriteUnauthorized(w, r, "")
		return
	}

	var valErrors []errors.ValidationError
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		valErrors = append(valErrors, errors.ValidationError{Field: "q", Message: model.ErrInvalidNewsQuery.Error()})
	}

	limit, err := parseOptionalIntParam(r.URL.Query().Get("limit"), "limit")
	if err != nil {
		valErrors = append(valErrors, errors.ValidationError{Field: "limit", Message: err.Error()})
	}

	providers, pErrs := parseProvidersParam(r.URL.Query().Get("providers"))
	valErrors = append(valErrors, pErrs...)

	if len(valErrors) > 0 {
		middleware.HandleError(w, r, errors.NewValidationErrors(valErrors))
		return
	}

	forceRefresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "true")
	res, err := h.newsUseCase.SearchNews(r.Context(), inbound.NewsSearchParams{
		Query:     q,
		Limit:     limit,
		Providers: providers,
		Refresh:   forceRefresh,
	})
	if err != nil {
		middleware.HandleError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(toNewsResponse(res))
}

// GetPortfolioNews is GET /api/v1/news/portfolio[?limit=25][&maxAssets=5][&providers=google_news,gdelt,guardian][&refresh=true].
func (h *NewsHandler) GetPortfolioNews(w http.ResponseWriter, r *http.Request) {
	userId, err := middleware.GetUserFromContext(r.Context())
	if err != nil {
		middleware.WriteUnauthorized(w, r, "")
		return
	}

	var valErrors []errors.ValidationError
	limit, err := parseOptionalIntParam(r.URL.Query().Get("limit"), "limit")
	if err != nil {
		valErrors = append(valErrors, errors.ValidationError{Field: "limit", Message: err.Error()})
	}

	maxAssets, err := parseOptionalIntParam(r.URL.Query().Get("maxAssets"), "maxAssets")
	if err != nil {
		valErrors = append(valErrors, errors.ValidationError{Field: "maxAssets", Message: err.Error()})
	}

	providers, pErrs := parseProvidersParam(r.URL.Query().Get("providers"))
	valErrors = append(valErrors, pErrs...)

	if len(valErrors) > 0 {
		middleware.HandleError(w, r, errors.NewValidationErrors(valErrors))
		return
	}

	forceRefresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "true")
	res, err := h.newsUseCase.GetPortfolioNews(r.Context(), inbound.PortfolioNewsParams{
		UserId:    userId,
		Limit:     limit,
		MaxAssets: maxAssets,
		Providers: providers,
		Refresh:   forceRefresh,
	})
	if err != nil {
		middleware.HandleError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(toNewsResponse(res))
}

func parseOptionalIntParam(raw, field string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, errors.ValidationError{Field: field, Message: field + " must be an integer"}
	}
	return v, nil
}

func parseProvidersParam(raw string) ([]model.NewsProvider, []errors.ValidationError) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	providers := make([]model.NewsProvider, 0, len(parts))
	var valErrs []errors.ValidationError
	for _, p := range parts {
		item := strings.TrimSpace(p)
		if item == "" {
			continue
		}
		if strings.EqualFold(item, string(model.NewsProviderAll)) {
			providers = append(providers, model.NewsProviderAll)
			continue
		}
		parsed, err := model.ParseNewsProvider(item)
		if err != nil {
			valErrs = append(valErrs, errors.ValidationError{Field: "providers", Message: err.Error()})
			continue
		}
		providers = append(providers, parsed)
	}
	return providers, valErrs
}

func toNewsResponse(res inbound.NewsResult) dto.NewsResponse {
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
