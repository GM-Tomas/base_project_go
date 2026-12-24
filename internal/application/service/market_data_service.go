package service

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	domainService "github.com/GM-Tomas/base_project_go/internal/domain/service"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/GM-Tomas/base_project_go/internal/parallel"
	"golang.org/x/sync/singleflight"
)

const (
	defaultCryptoTTL    = 30 * time.Second
	defaultStockTTL     = 60 * time.Second
	defaultBYMATTL      = 90 * time.Second
	defaultFXTTL        = 120 * time.Second
	minRefreshCooldown  = 5 * time.Second
)

// MarketDataService resolves near-real-time market quotes and Argentine FX rates with a two-level cache
// (in-memory L1 + shared MongoDB L2), singleflight deduplication, and stale-on-error resilience.
// It only fetches instruments that are actually requested or held by the user.
type MarketDataService struct {
	provider    outbound.MarketDataProvider
	cache       outbound.PriceCacheRepository // optional L2 cache (MongoDB)
	holdings    outbound.HoldingRepository
	preferences outbound.PreferencesRepository
	clock       Clock

	cryptoTTL time.Duration
	stockTTL  time.Duration
	bymaTTL   time.Duration
	fxTTL     time.Duration

	mu       sync.RWMutex
	l1Quotes map[model.InstrumentKey]model.Quote
	l1FX     *model.FXRates

	sf singleflight.Group
}

func NewMarketDataService(
	provider outbound.MarketDataProvider,
	cache outbound.PriceCacheRepository,
	holdings outbound.HoldingRepository,
	preferences outbound.PreferencesRepository,
	clock Clock,
) *MarketDataService {
	if clock == nil {
		clock = RealClock
	}
	return &MarketDataService{
		provider:    provider,
		cache:       cache,
		holdings:    holdings,
		preferences: preferences,
		clock:       clock,
		cryptoTTL:   defaultCryptoTTL,
		stockTTL:    defaultStockTTL,
		bymaTTL:     defaultBYMATTL,
		fxTTL:       defaultFXTTL,
		l1Quotes:    make(map[model.InstrumentKey]model.Quote),
	}
}

var (
	_ inbound.MarketUseCase    = (*MarketDataService)(nil)
	_ outbound.HoldingValuator = (*MarketDataService)(nil)
)

func (s *MarketDataService) ttlFor(kind model.AssetKind) time.Duration {
	switch kind {
	case model.AssetKindCrypto:
		return s.cryptoTTL
	case model.AssetKindStock:
		return s.stockTTL
	case model.AssetKindFX:
		return s.fxTTL
	default:
		return s.bymaTTL
	}
}

// GetFXRates returns Argentine USD/ARS exchange rates from L1 -> L2 -> upstream provider, falling back
// to stale cached rates if upstream providers fail.
func (s *MarketDataService) GetFXRates(ctx context.Context, forceRefresh bool) (model.FXRates, error) {
	now := s.clock()
	var staleCandidate *model.FXRates

	s.mu.RLock()
	if s.l1FX != nil {
		cp := *s.l1FX
		staleCandidate = &cp
		age := now.Sub(cp.UpdatedAt)
		if (!forceRefresh && age <= s.fxTTL) || (forceRefresh && age < minRefreshCooldown) {
			s.mu.RUnlock()
			cp.Stale = false
			return cp, nil
		}
	}
	s.mu.RUnlock()

	if !forceRefresh && s.cache != nil {
		if stored, err := s.cache.GetFXRates(ctx); err == nil && stored != nil {
			s.mu.Lock()
			cp := *stored
			s.l1FX = &cp
			s.mu.Unlock()
			if now.Sub(stored.UpdatedAt) <= s.fxTTL {
				stored.Stale = false
				return *stored, nil
			}
			staleCandidate = stored
		}
	}

	if s.provider == nil {
		if staleCandidate != nil {
			staleCandidate.Stale = true
			return *staleCandidate, nil
		}
		return model.FXRates{}, appErrors.NewMarketDataUnavailableError("FX rate providers are not configured")
	}

	res, err, _ := s.sf.Do("fx_rates", func() (any, error) {
		fresh, err := s.provider.FetchFXRates(ctx)
		if err != nil {
			return model.FXRates{}, err
		}
		if fresh.UpdatedAt.IsZero() {
			fresh.UpdatedAt = s.clock()
		}
		fresh.Stale = false
		s.mu.Lock()
		cp := fresh
		s.l1FX = &cp
		s.mu.Unlock()
		if s.cache != nil {
			_ = s.cache.UpsertFXRates(ctx, fresh)
		}
		return fresh, nil
	})
	if err == nil {
		return res.(model.FXRates), nil
	}
	if staleCandidate != nil {
		staleCandidate.Stale = true
		return *staleCandidate, nil
	}
	if s.cache != nil {
		if stored, cErr := s.cache.GetFXRates(ctx); cErr == nil && stored != nil {
			stored.Stale = true
			return *stored, nil
		}
	}
	return model.FXRates{}, appErrors.NewMarketDataUnavailableError("Unable to fetch Argentine FX rates right now")
}

// ResolveQuotes fetches quotes ONLY for the requested keys via L1 -> L2 -> singleflight upstream fetch,
// keeping expired entries as stale fallbacks if an upstream provider fails.
func (s *MarketDataService) ResolveQuotes(
	ctx context.Context,
	keys []model.InstrumentKey,
	forceRefresh bool,
) map[model.InstrumentKey]model.Quote {
	resolved := make(map[model.InstrumentKey]model.Quote, len(keys))
	if len(keys) == 0 {
		return resolved
	}

	unique := uniqueKeys(keys)
	now := s.clock()
	stale := make(map[model.InstrumentKey]model.Quote)
	var needL2 []model.InstrumentKey

	// 1. Check L1 RAM cache.
	s.mu.RLock()
	for _, k := range unique {
		if q, ok := s.l1Quotes[k]; ok {
			age := now.Sub(q.QuotedAt)
			ttl := s.ttlFor(k.Kind)
			if (!forceRefresh && age <= ttl) || (forceRefresh && age < minRefreshCooldown) {
				q.Stale = false
				resolved[k] = q
				continue
			}
			stale[k] = q
		}
		needL2 = append(needL2, k)
	}
	s.mu.RUnlock()

	// 2. Check L2 shared MongoDB cache for anything not fresh in L1.
	var needUpstream []model.InstrumentKey
	if len(needL2) > 0 && s.cache != nil {
		if stored, err := s.cache.GetQuotes(ctx, needL2); err == nil {
			s.mu.Lock()
			for _, k := range needL2 {
				q, ok := stored[k]
				if !ok {
					needUpstream = append(needUpstream, k)
					continue
				}
				// Keep the newer entry between L1 and L2.
				if prev, had := stale[k]; !had || q.QuotedAt.After(prev.QuotedAt) {
					stale[k] = q
					s.l1Quotes[k] = q
				}
				if !forceRefresh && now.Sub(q.QuotedAt) <= s.ttlFor(k.Kind) {
					q.Stale = false
					resolved[k] = q
				} else {
					needUpstream = append(needUpstream, k)
				}
			}
			s.mu.Unlock()
		} else {
			needUpstream = needL2
		}
	} else {
		needUpstream = needL2
	}

	// 3. Fetch only missing/expired keys from upstream providers (deduplicated via singleflight).
	if len(needUpstream) > 0 && s.provider != nil {
		sfKey := "quotes:" + joinKeys(needUpstream)
		res, _, _ := s.sf.Do(sfKey, func() (any, error) {
			fetched, err := s.provider.FetchQuotes(ctx, needUpstream)
			if len(fetched) > 0 {
				toPersist := make([]model.Quote, 0, len(fetched))
				s.mu.Lock()
				for k, q := range fetched {
					if q.QuotedAt.IsZero() {
						q.QuotedAt = s.clock()
					}
					q.Stale = false
					s.l1Quotes[k] = q
					toPersist = append(toPersist, q)
				}
				s.mu.Unlock()
				if s.cache != nil {
					_ = s.cache.UpsertQuotes(ctx, toPersist)
				}
			}
			return fetched, err
		})
		if fetched, ok := res.(map[model.InstrumentKey]model.Quote); ok {
			for k, q := range fetched {
				q.Stale = false
				resolved[k] = q
			}
		}
	}

	// 4. Fall back to stale cached quotes for anything upstream failed to return.
	for _, k := range unique {
		if _, ok := resolved[k]; ok {
			continue
		}
		if q, ok := stale[k]; ok {
			q.Stale = true
			resolved[k] = q
		}
	}
	return resolved
}

// GetQuotes serves GET /market/quotes for any requested list of KIND:SYMBOL keys.
func (s *MarketDataService) GetQuotes(
	ctx context.Context,
	keys []model.InstrumentKey,
	fxOverride *model.FXRateType,
	forceRefresh bool,
) (inbound.MarketQuotesResult, error) {
	now := s.clock()
	unique := uniqueKeys(keys)

	var (
		quotes map[model.InstrumentKey]model.Quote
		fx     model.FXRates
		fxErr  error
		needFX bool
	)
	for _, k := range unique {
		if k.Kind.IsBYMA() || k.Kind == model.AssetKindFX {
			needFX = true
			break
		}
	}

	tasks := []func(context.Context) error{
		func(ctx context.Context) error {
			quotes = s.ResolveQuotes(ctx, unique, forceRefresh)
			return nil
		},
	}
	if needFX {
		tasks = append(tasks, func(ctx context.Context) error {
			fx, fxErr = s.GetFXRates(ctx, forceRefresh)
			return nil
		})
	}
	_ = parallel.Run(ctx, tasks...)

	// If any non-BYMA quote came back in ARS (e.g. Yahoo .BA), fetch FX now.
	if !needFX {
		for _, q := range quotes {
			if q.Currency == model.CurrencyARS {
				fx, fxErr = s.GetFXRates(ctx, forceRefresh)
				needFX = true
				break
			}
		}
	}

	pref := model.ArsFxRateAuto
	if fxOverride != nil {
		pref = model.ArsFxRatePreference(*fxOverride)
	}

	out := inbound.MarketQuotesResult{
		Quotes:      make([]inbound.ResolvedQuote, 0, len(unique)),
		Missing:     []model.InstrumentKey{},
		EvaluatedAt: now,
	}
	if needFX && fxErr == nil {
		fxCopy := fx
		out.FXRates = &fxCopy
	}

	for _, k := range unique {
		q, ok := quotes[k]
		if !ok {
			out.Missing = append(out.Missing, k)
			continue
		}
		out.Quotes = append(out.Quotes, resolveQuoteToUSD(q, fx, pref))
	}
	return out, nil
}

// GetPortfolioQuotes resolves quotes strictly for the market instruments currently held by userId.
func (s *MarketDataService) GetPortfolioQuotes(
	ctx context.Context,
	userId model.UserId,
	forceRefresh bool,
) (inbound.PortfolioQuotesResult, error) {
	now := s.clock()
	var (
		holdings []model.Holding
		prefs    model.Preferences
		fx       model.FXRates
		fxErr    error
	)
	err := parallel.Run(ctx,
		func(ctx context.Context) (err error) {
			holdings, err = s.holdings.FindAll(ctx, userId)
			return err
		},
		func(ctx context.Context) error {
			prefs = s.userPreferences(ctx, userId)
			return nil
		},
		func(ctx context.Context) error {
			fx, fxErr = s.GetFXRates(ctx, forceRefresh)
			return nil
		},
	)
	if err != nil {
		return inbound.PortfolioQuotesResult{}, err
	}

	keys := marketKeysOf(holdings)
	quotes := s.ResolveQuotes(ctx, keys, forceRefresh)

	result := inbound.PortfolioQuotesResult{
		Quotes:      make([]inbound.ResolvedQuote, 0, len(keys)),
		Missing:     []model.InstrumentKey{},
		EvaluatedAt: now,
	}
	if fxErr == nil {
		result.FXRates = fx
	}
	for _, k := range keys {
		q, ok := quotes[k]
		if !ok {
			result.Missing = append(result.Missing, k)
			continue
		}
		result.Quotes = append(result.Quotes, resolveQuoteToUSD(q, fx, prefs.ArsFxRate))
	}
	return result, nil
}

// ValuateHoldings enriches ONLY the user's MARKET holdings with live/cached prices and FX rates.
// If the user holds no MARKET assets, it returns immediately with zero cache or network overhead.
func (s *MarketDataService) ValuateHoldings(
	ctx context.Context,
	userId model.UserId,
	holdings []model.Holding,
) ([]model.Holding, error) {
	keys := marketKeysOf(holdings)
	if len(keys) == 0 {
		return holdings, nil
	}

	var (
		prefs  model.Preferences
		quotes map[model.InstrumentKey]model.Quote
		fx     model.FXRates
	)
	needFX := holdingsMayNeedFX(holdings)
	tasks := []func(context.Context) error{
		func(ctx context.Context) error {
			prefs = s.userPreferences(ctx, userId)
			return nil
		},
		func(ctx context.Context) error {
			quotes = s.ResolveQuotes(ctx, keys, false)
			return nil
		},
	}
	if needFX {
		tasks = append(tasks, func(ctx context.Context) error {
			fx, _ = s.GetFXRates(ctx, false)
			return nil
		})
	}
	_ = parallel.Run(ctx, tasks...)

	if !needFX {
		for _, q := range quotes {
			if q.Currency == model.CurrencyARS {
				fx, _ = s.GetFXRates(ctx, false)
				break
			}
		}
	}

	now := s.clock()
	out := make([]model.Holding, len(holdings))
	for i, h := range holdings {
		if !h.IsMarketPriced() {
			out[i] = h
			continue
		}
		var qPtr *model.Quote
		if q, ok := quotes[h.Instrument.Key()]; ok {
			qCopy := q
			qPtr = &qCopy
		}
		out[i], _ = domainService.ValuateHolding(h, qPtr, fx, prefs.ArsFxRate, now)
	}
	return out, nil
}

// ValuateHolding values a single MARKET holding (used on create/edit so the stored Value starts accurate).
func (s *MarketDataService) ValuateHolding(
	ctx context.Context,
	userId model.UserId,
	holding model.Holding,
) (model.Holding, bool, error) {
	if !holding.IsMarketPriced() {
		return holding, false, nil
	}
	valued, err := s.ValuateHoldings(ctx, userId, []model.Holding{holding})
	if err != nil {
		return holding, false, err
	}
	h := valued[0]
	live := h.LiveQuote != nil && h.LiveQuote.Source != "stored_fallback"
	return h, live, nil
}

func (s *MarketDataService) userPreferences(ctx context.Context, userId model.UserId) model.Preferences {
	if s.preferences == nil {
		return model.DefaultPreferences()
	}
	stored, err := s.preferences.Find(ctx, userId)
	if err != nil || stored == nil {
		return model.DefaultPreferences()
	}
	return *stored
}

func resolveQuoteToUSD(q model.Quote, fx model.FXRates, pref model.ArsFxRatePreference) inbound.ResolvedQuote {
	inst := model.Instrument{Kind: q.Key.Kind, Symbol: q.Key.Symbol}
	rateType := domainService.ResolveFXRateType(inst, pref)
	rq := inbound.ResolvedQuote{
		Key:       q.Key,
		Price:     q.Price,
		Currency:  q.Currency,
		ChangePct: q.ChangePct,
		Source:    q.Source,
		QuotedAt:  q.QuotedAt,
		Stale:     q.Stale,
	}
	if unitUsd, _, fxUsed, fxVal, ok := domainService.QuoteToUsd(q, "", fx, rateType); ok {
		u := unitUsd
		rq.PriceUsd = &u
		rq.FxRateUsed = fxUsed
		rq.FxRateValue = fxVal
		if q.Currency == model.CurrencyARS && fx.Stale {
			rq.Stale = true
		}
	}
	return rq
}

func marketKeysOf(holdings []model.Holding) []model.InstrumentKey {
	var keys []model.InstrumentKey
	seen := make(map[model.InstrumentKey]bool)
	for _, h := range holdings {
		if !h.IsMarketPriced() {
			continue
		}
		k := h.Instrument.Key()
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

func holdingsMayNeedFX(holdings []model.Holding) bool {
	for _, h := range holdings {
		if !h.IsMarketPriced() {
			continue
		}
		inst := h.Instrument
		if inst.QuoteCurrency == model.CurrencyARS || inst.Kind.IsBYMA() ||
			(inst.Kind == model.AssetKindFX && strings.EqualFold(inst.Symbol, model.CurrencyARS)) {
			return true
		}
	}
	return false
}

func uniqueKeys(keys []model.InstrumentKey) []model.InstrumentKey {
	out := make([]model.InstrumentKey, 0, len(keys))
	for _, k := range keys {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func joinKeys(keys []model.InstrumentKey) string {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k.String()
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}
