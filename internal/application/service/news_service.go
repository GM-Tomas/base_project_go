package service

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"golang.org/x/sync/singleflight"
)

const (
	defaultNewsCacheTTL            = 5 * time.Minute
	degradedNewsCacheTTL           = 1 * time.Minute
	defaultNewsRefreshCooldown     = 15 * time.Second
	defaultNewsProviderTimeout     = 6 * time.Second
	defaultNewsRateLimitCooldown   = 30 * time.Second
	maxNewsRateLimitCooldown       = 5 * time.Minute
	maxPortfolioQueryConcurrency   = 3
	maxNewsCacheEntries            = 200
)

// NewsServiceConfig allows tuning timeouts, cache TTLs, and cooldowns (useful in tests).
type NewsServiceConfig struct {
	CacheTTL          time.Duration
	DegradedCacheTTL  time.Duration
	RefreshCooldown   time.Duration
	ProviderTimeout   time.Duration
	RateLimitCooldown time.Duration
	TitleThreshold    float64
}

type cachedNewsEntry struct {
	result    inbound.NewsResult
	expiresAt time.Time
	fetchedAt time.Time
}

// NewsService aggregates free news providers concurrently, tolerating individual timeouts,
// HTTP errors (including 429 rate limits on GDELT), and unconfigured optional providers.
// Results are deduplicated by canonical URL or title similarity and sorted newest-first.
type NewsService struct {
	providers []outbound.NewsProvider
	holdings  outbound.HoldingRepository
	valuator  outbound.HoldingValuator
	clock     Clock

	cacheTTL          time.Duration
	degradedCacheTTL  time.Duration
	refreshCooldown   time.Duration
	providerTimeout   time.Duration
	rateLimitCooldown time.Duration
	titleThreshold    float64

	mu             sync.RWMutex
	cache          map[string]cachedNewsEntry
	rateLimitUntil map[model.NewsProvider]time.Time

	sf singleflight.Group
}

func NewNewsService(
	providers []outbound.NewsProvider,
	holdings outbound.HoldingRepository,
	valuator outbound.HoldingValuator,
	clock Clock,
	opts ...NewsServiceConfig,
) *NewsService {
	if clock == nil {
		clock = RealClock
	}
	var cfg NewsServiceConfig
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = defaultNewsCacheTTL
	}
	if cfg.DegradedCacheTTL <= 0 {
		cfg.DegradedCacheTTL = degradedNewsCacheTTL
	}
	if cfg.RefreshCooldown <= 0 {
		cfg.RefreshCooldown = defaultNewsRefreshCooldown
	}
	if cfg.ProviderTimeout <= 0 {
		cfg.ProviderTimeout = defaultNewsProviderTimeout
	}
	if cfg.RateLimitCooldown <= 0 {
		cfg.RateLimitCooldown = defaultNewsRateLimitCooldown
	}
	if cfg.TitleThreshold <= 0 || cfg.TitleThreshold > 1 {
		cfg.TitleThreshold = model.DefaultTitleSimilarityThreshold
	}

	copied := make([]outbound.NewsProvider, 0, len(providers))
	for _, p := range providers {
		if p != nil {
			copied = append(copied, p)
		}
	}

	return &NewsService{
		providers:         copied,
		holdings:          holdings,
		valuator:          valuator,
		clock:             clock,
		cacheTTL:          cfg.CacheTTL,
		degradedCacheTTL:  cfg.DegradedCacheTTL,
		refreshCooldown:   cfg.RefreshCooldown,
		providerTimeout:   cfg.ProviderTimeout,
		rateLimitCooldown: cfg.RateLimitCooldown,
		titleThreshold:    cfg.TitleThreshold,
		cache:             make(map[string]cachedNewsEntry),
		rateLimitUntil:    make(map[model.NewsProvider]time.Time),
	}
}

var _ inbound.NewsUseCase = (*NewsService)(nil)

// SearchNews fetches normalized news for a single explicit search query.
func (s *NewsService) SearchNews(ctx context.Context, params inbound.NewsSearchParams) (inbound.NewsResult, error) {
	query, err := model.ValidateNewsQuery(params.Query)
	if err != nil {
		return inbound.NewsResult{}, appErrors.NewValidationErrors([]appErrors.ValidationError{
			{Field: "q", Message: err.Error()},
		})
	}
	limit, err := resolveNewsLimit(params.Limit)
	if err != nil {
		return inbound.NewsResult{}, err
	}
	selected, err := s.selectProviders(params.Providers)
	if err != nil {
		return inbound.NewsResult{}, err
	}

	queries := []model.AssetNewsQuery{{Query: query}}
	return s.fetchAggregated(ctx, queries, selected, limit, params.Refresh), nil
}

// GetPortfolioNews derives queries from the user's holdings (MARKET and MANUAL alike) and
// returns aggregated, deduplicated, newest-first normalized news across enabled providers.
func (s *NewsService) GetPortfolioNews(ctx context.Context, params inbound.PortfolioNewsParams) (inbound.NewsResult, error) {
	limit, err := resolveNewsLimit(params.Limit)
	if err != nil {
		return inbound.NewsResult{}, err
	}
	maxAssets := params.MaxAssets
	if maxAssets == 0 {
		maxAssets = model.DefaultPortfolioNewsAssets
	}
	if maxAssets < 0 || maxAssets > model.MaxPortfolioNewsAssets {
		return inbound.NewsResult{}, appErrors.NewValidationErrors([]appErrors.ValidationError{
			{Field: "maxAssets", Message: model.ErrInvalidMaxAssets.Error()},
		})
	}
	selected, err := s.selectProviders(params.Providers)
	if err != nil {
		return inbound.NewsResult{}, err
	}
	if s.holdings == nil {
		return inbound.NewsResult{}, fmt.Errorf("holdings repository is not configured")
	}

	holdings, err := s.holdings.FindAll(ctx, params.UserId)
	if err != nil {
		return inbound.NewsResult{}, err
	}
	if len(holdings) == 0 {
		return s.emptyResult(selected, s.clock().UTC()), nil
	}

	// Best-effort live valuation so MARKET holdings sort accurately by current USD weight.
	if s.valuator != nil {
		if valuated, err := s.valuator.ValuateHoldings(ctx, params.UserId, holdings); err == nil {
			holdings = valuated
		}
	}

	queries := model.BuildPortfolioNewsQueries(holdings, maxAssets)
	if len(queries) == 0 {
		return s.emptyResult(selected, s.clock().UTC()), nil
	}

	return s.fetchAggregated(ctx, queries, selected, limit, params.Refresh), nil
}

func resolveNewsLimit(raw int) (int, error) {
	if raw == 0 {
		return model.DefaultNewsLimit, nil
	}
	if raw < 0 || raw > model.MaxNewsLimit {
		return 0, appErrors.NewValidationErrors([]appErrors.ValidationError{
			{Field: "limit", Message: model.ErrInvalidNewsLimit.Error()},
		})
	}
	return raw, nil
}

func (s *NewsService) selectProviders(requested []model.NewsProvider) ([]outbound.NewsProvider, error) {
	byName := make(map[model.NewsProvider]outbound.NewsProvider, len(s.providers))
	for _, p := range s.providers {
		byName[p.Name()] = p
	}
	if len(requested) == 0 {
		out := make([]outbound.NewsProvider, 0, len(model.DefaultNewsProviders))
		for _, def := range model.DefaultNewsProviders {
			if p, ok := byName[def]; ok {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
		return s.providers, nil
	}

	seen := make(map[model.NewsProvider]bool, len(requested))
	out := make([]outbound.NewsProvider, 0, len(requested))
	for _, raw := range requested {
		trimmed := strings.ToLower(strings.TrimSpace(string(raw)))
		if model.NewsProvider(trimmed) == model.NewsProviderAll {
			return s.providers, nil
		}
		parsed, err := model.ParseNewsProvider(trimmed)
		if err != nil {
			return nil, appErrors.NewValidationErrors([]appErrors.ValidationError{
				{Field: "providers", Message: err.Error()},
			})
		}
		if seen[parsed] {
			continue
		}
		seen[parsed] = true
		if p, ok := byName[parsed]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *NewsService) emptyResult(providers []outbound.NewsProvider, now time.Time) inbound.NewsResult {
	statuses := make([]model.NewsProviderStatus, 0, len(providers))
	for _, p := range providers {
		statuses = append(statuses, model.NewsProviderStatus{
			Provider: p.Name(),
			Status:   model.NewsStatusSkipped,
		})
	}
	return inbound.NewsResult{
		Articles:  []model.NewsArticle{},
		Queries:   []model.AssetNewsQuery{},
		Providers: statuses,
		FetchedAt: now,
	}
}

func newsCacheKey(queries []model.AssetNewsQuery, providers []outbound.NewsProvider, limit int) string {
	qParts := make([]string, len(queries))
	for i, q := range queries {
		qParts[i] = strings.ToLower(q.Query)
	}
	sort.Strings(qParts)

	pParts := make([]string, len(providers))
	for i, p := range providers {
		pParts[i] = string(p.Name())
	}
	sort.Strings(pParts)

	return fmt.Sprintf("q=%s|p=%s|l=%d", strings.Join(qParts, "\x1f"), strings.Join(pParts, ","), limit)
}

func cloneNewsResult(r inbound.NewsResult) inbound.NewsResult {
	articles := make([]model.NewsArticle, len(r.Articles))
	for i, a := range r.Articles {
		cp := a
		if a.UpdatedAt != nil {
			t := *a.UpdatedAt
			cp.UpdatedAt = &t
		}
		if a.ContentPreview != nil {
			s := *a.ContentPreview
			cp.ContentPreview = &s
		}
		articles[i] = cp
	}
	queries := slices.Clone(r.Queries)
	if queries == nil {
		queries = []model.AssetNewsQuery{}
	}
	statuses := slices.Clone(r.Providers)
	if statuses == nil {
		statuses = []model.NewsProviderStatus{}
	}
	return inbound.NewsResult{
		Articles:  articles,
		Queries:   queries,
		Providers: statuses,
		FetchedAt: r.FetchedAt,
	}
}

func (s *NewsService) fetchAggregated(
	ctx context.Context,
	queries []model.AssetNewsQuery,
	providers []outbound.NewsProvider,
	limit int,
	forceRefresh bool,
) inbound.NewsResult {
	key := newsCacheKey(queries, providers, limit)
	now := s.clock().UTC()

	s.mu.RLock()
	cached, hasCached := s.cache[key]
	s.mu.RUnlock()
	if hasCached {
		if (!forceRefresh && now.Before(cached.expiresAt)) ||
			(forceRefresh && now.Sub(cached.fetchedAt) < s.refreshCooldown) {
			return cloneNewsResult(cached.result)
		}
	}

	val, _, _ := s.sf.Do(key, func() (any, error) {
		res := s.fanOut(ctx, queries, providers, limit)
		s.storeCache(key, res)
		return res, nil
	})
	return cloneNewsResult(val.(inbound.NewsResult))
}

func (s *NewsService) storeCache(key string, res inbound.NewsResult) {
	okCount := 0
	failCount := 0
	for _, st := range res.Providers {
		switch st.Status {
		case model.NewsStatusOK:
			okCount++
		case model.NewsStatusError, model.NewsStatusRateLimited:
			failCount++
		}
	}
	// Never cache a total outage so the next request retries immediately once providers recover.
	if okCount == 0 && failCount > 0 {
		return
	}

	ttl := s.cacheTTL
	if failCount > 0 {
		ttl = s.degradedCacheTTL
	}

	now := res.FetchedAt
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) >= maxNewsCacheEntries {
		for k, entry := range s.cache {
			if !now.Before(entry.expiresAt) {
				delete(s.cache, k)
			}
		}
		if len(s.cache) >= maxNewsCacheEntries {
			clear(s.cache)
		}
	}
	s.cache[key] = cachedNewsEntry{
		result:    cloneNewsResult(res),
		fetchedAt: now,
		expiresAt: now.Add(ttl),
	}
}

func (s *NewsService) isInRateLimitCooldown(p model.NewsProvider, now time.Time) (time.Time, bool) {
	s.mu.RLock()
	until, ok := s.rateLimitUntil[p]
	s.mu.RUnlock()
	if ok && now.Before(until) {
		return until, true
	}
	return time.Time{}, false
}

func (s *NewsService) recordRateLimit(p model.NewsProvider, retryAfter time.Duration, now time.Time) {
	cooldown := s.rateLimitCooldown
	if retryAfter > cooldown {
		cooldown = retryAfter
	}
	if cooldown > maxNewsRateLimitCooldown {
		cooldown = maxNewsRateLimitCooldown
	}
	s.mu.Lock()
	s.rateLimitUntil[p] = now.Add(cooldown)
	s.mu.Unlock()
}

func (s *NewsService) fanOut(
	ctx context.Context,
	queries []model.AssetNewsQuery,
	providers []outbound.NewsProvider,
	limit int,
) inbound.NewsResult {
	type providerOutcome struct {
		articles []model.NewsArticle
		status   model.NewsProviderStatus
	}

	outcomes := make([]providerOutcome, len(providers))

	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(idx int, prov outbound.NewsProvider) {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					outcomes[idx] = providerOutcome{
						status: model.NewsProviderStatus{
							Provider: prov.Name(),
							Status:   model.NewsStatusError,
							Error:    fmt.Sprintf("provider panicked: %v", rec),
						},
					}
				}
			}()

			now := s.clock().UTC()
			if !prov.Enabled() {
				outcomes[idx] = providerOutcome{
					status: model.NewsProviderStatus{
						Provider: prov.Name(),
						Status:   model.NewsStatusSkipped,
					},
				}
				return
			}
			if until, limited := s.isInRateLimitCooldown(prov.Name(), now); limited {
				outcomes[idx] = providerOutcome{
					status: model.NewsProviderStatus{
						Provider: prov.Name(),
						Status:   model.NewsStatusRateLimited,
						Error:    fmt.Sprintf("rate-limit cooldown active until %s", until.UTC().Format(time.RFC3339)),
					},
				}
				return
			}

			articles, status := s.fetchFromProvider(ctx, prov, queries, limit)
			outcomes[idx] = providerOutcome{articles: articles, status: status}
		}(i, p)
	}
	wg.Wait()

	var allArticles []model.NewsArticle
	statuses := make([]model.NewsProviderStatus, len(outcomes))
	for i, o := range outcomes {
		allArticles = append(allArticles, o.articles...)
		statuses[i] = o.status
	}

	deduped := model.DeduplicateAndSortNews(allArticles, s.titleThreshold)
	if len(deduped) > limit {
		deduped = deduped[:limit]
	}

	return inbound.NewsResult{
		Articles:  deduped,
		Queries:   slices.Clone(queries),
		Providers: statuses,
		FetchedAt: s.clock().UTC(),
	}
}

func (s *NewsService) fetchFromProvider(
	ctx context.Context,
	prov outbound.NewsProvider,
	assetQueries []model.AssetNewsQuery,
	limit int,
) ([]model.NewsArticle, model.NewsProviderStatus) {
	status := model.NewsProviderStatus{Provider: prov.Name()}

	// Providers with strict rate limits (e.g., GDELT) receive one combined OR query for portfolio requests.
	if len(assetQueries) > 1 {
		if combiner, ok := prov.(outbound.CombinedQueryProvider); ok {
			rawQueries := make([]string, len(assetQueries))
			for i, aq := range assetQueries {
				rawQueries[i] = aq.Query
			}
			if combined := strings.TrimSpace(combiner.CombineQueries(rawQueries)); combined != "" {
				assetQueries = []model.AssetNewsQuery{{Query: combined}}
			}
		}
	}

	pCtx, cancel := context.WithTimeout(ctx, s.providerTimeout)
	defer cancel()

	if len(assetQueries) == 1 {
		articles, err := prov.FetchNews(pCtx, outbound.NewsFetchRequest{
			Query:         assetQueries[0].Query,
			InstrumentKey: assetQueries[0].InstrumentKey,
			Limit:         limit,
		})
		if err != nil {
			if retryAfter, limited := outbound.RateLimitInfo(err); limited {
				s.recordRateLimit(prov.Name(), retryAfter, s.clock().UTC())
				status.Status = model.NewsStatusRateLimited
			} else {
				status.Status = model.NewsStatusError
			}
			status.Error = err.Error()
			return nil, status
		}
		status.Status = model.NewsStatusOK
		status.Count = len(articles)
		return articles, status
	}

	// Per-asset queries run with bounded concurrency so every holding gets representation without bursting.
	perQueryLimit := max(5, (limit+len(assetQueries)-1)/len(assetQueries)*2)
	if perQueryLimit > limit {
		perQueryLimit = limit
	}

	type queryRes struct {
		articles []model.NewsArticle
		err      error
	}
	results := make([]queryRes, len(assetQueries))
	sem := make(chan struct{}, maxPortfolioQueryConcurrency)
	var wg sync.WaitGroup
	for i, aq := range assetQueries {
		wg.Add(1)
		go func(idx int, q model.AssetNewsQuery) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-pCtx.Done():
				results[idx] = queryRes{err: pCtx.Err()}
				return
			}
			arts, err := prov.FetchNews(pCtx, outbound.NewsFetchRequest{
				Query:         q.Query,
				InstrumentKey: q.InstrumentKey,
				Limit:         perQueryLimit,
			})
			results[idx] = queryRes{articles: arts, err: err}
		}(i, aq)
	}
	wg.Wait()

	var (
		collected    []model.NewsArticle
		successCount int
		lastErr      error
		rateLimited  bool
		retryAfter   time.Duration
	)
	for _, r := range results {
		if r.err != nil {
			lastErr = r.err
			if ra, rl := outbound.RateLimitInfo(r.err); rl {
				rateLimited = true
				if ra > retryAfter {
					retryAfter = ra
				}
			}
			continue
		}
		successCount++
		collected = append(collected, r.articles...)
	}

	if rateLimited {
		s.recordRateLimit(prov.Name(), retryAfter, s.clock().UTC())
	}
	if successCount == 0 && lastErr != nil {
		if rateLimited {
			status.Status = model.NewsStatusRateLimited
		} else {
			status.Status = model.NewsStatusError
		}
		status.Error = lastErr.Error()
		return nil, status
	}

	status.Status = model.NewsStatusOK
	status.Count = len(collected)
	if lastErr != nil {
		status.Error = "partial failure: " + lastErr.Error()
	}
	return collected, status
}
