package service_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/service"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeMarketProvider struct {
	mu           sync.Mutex
	quotes       map[model.InstrumentKey]model.Quote
	fx           model.FXRates
	quoteErr     error
	fxErr        error
	quoteCalls   atomic.Int32
	fxCalls      atomic.Int32
	lastAsked    []model.InstrumentKey
	fetchDelay   time.Duration
}

func (f *fakeMarketProvider) FetchQuotes(ctx context.Context, keys []model.InstrumentKey) (map[model.InstrumentKey]model.Quote, error) {
	f.quoteCalls.Add(1)
	if f.fetchDelay > 0 {
		time.Sleep(f.fetchDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastAsked = append([]model.InstrumentKey(nil), keys...)
	if f.quoteErr != nil {
		return nil, f.quoteErr
	}
	out := make(map[model.InstrumentKey]model.Quote)
	for _, k := range keys {
		if q, ok := f.quotes[k]; ok {
			out[k] = q
		}
	}
	return out, nil
}

func (f *fakeMarketProvider) FetchFXRates(ctx context.Context) (model.FXRates, error) {
	f.fxCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fxErr != nil {
		return model.FXRates{}, f.fxErr
	}
	return f.fx, nil
}

type memPriceCache struct {
	mu     sync.RWMutex
	quotes map[model.InstrumentKey]model.Quote
	fx     *model.FXRates
}

func newMemPriceCache() *memPriceCache {
	return &memPriceCache{quotes: make(map[model.InstrumentKey]model.Quote)}
}

func (c *memPriceCache) GetQuotes(_ context.Context, keys []model.InstrumentKey) (map[model.InstrumentKey]model.Quote, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[model.InstrumentKey]model.Quote)
	for _, k := range keys {
		if q, ok := c.quotes[k]; ok {
			out[k] = q
		}
	}
	return out, nil
}

func (c *memPriceCache) UpsertQuotes(_ context.Context, quotes []model.Quote) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, q := range quotes {
		c.quotes[q.Key] = q
	}
	return nil
}

func (c *memPriceCache) GetFXRates(_ context.Context) (*model.FXRates, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.fx == nil {
		return nil, nil
	}
	cp := *c.fx
	return &cp, nil
}

func (c *memPriceCache) UpsertFXRates(_ context.Context, rates model.FXRates) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := rates
	c.fx = &cp
	return nil
}

type fakePrefsRepo struct {
	mu   sync.RWMutex
	data map[model.UserId]model.Preferences
}

func (r *fakePrefsRepo) Find(_ context.Context, userId model.UserId) (*model.Preferences, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if p, ok := r.data[userId]; ok {
		cp := p
		return &cp, nil
	}
	return nil, nil
}

func (r *fakePrefsRepo) Save(_ context.Context, userId model.UserId, p model.Preferences) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.data == nil {
		r.data = make(map[model.UserId]model.Preferences)
	}
	r.data[userId] = p
	return nil
}

func TestMarketDataService_TwoLevelCacheSingleflightAndStaleFallback(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	btcKey := model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: "BTC"}
	cedearKey := model.InstrumentKey{Kind: model.AssetKindCEDEAR, Symbol: "AAPL"}

	provider := &fakeMarketProvider{
		fetchDelay: 15 * time.Millisecond,
		quotes: map[model.InstrumentKey]model.Quote{
			btcKey:    {Key: btcKey, Price: decimal.NewFromInt(90000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now},
			cedearKey: {Key: cedearKey, Price: decimal.NewFromInt(17500), Currency: model.CurrencyARS, Source: "data912", QuotedAt: now},
		},
		fx: model.FXRates{
			Blue:      &model.FXRateQuote{Buy: decimal.NewFromInt(1680), Sell: decimal.NewFromInt(1700), Mid: decimal.NewFromInt(1690), UpdatedAt: now, Source: "dolarapi"},
			Mep:       &model.FXRateQuote{Buy: decimal.NewFromInt(1640), Sell: decimal.NewFromInt(1650), Mid: decimal.NewFromInt(1645), UpdatedAt: now, Source: "dolarapi"},
			Ccl:       &model.FXRateQuote{Buy: decimal.NewFromInt(1740), Sell: decimal.NewFromInt(1750), Mid: decimal.NewFromInt(1745), UpdatedAt: now, Source: "dolarapi"},
			UpdatedAt: now,
			Source:    "dolarapi",
		},
	}
	cache := newMemPriceCache()
	svc := service.NewMarketDataService(provider, cache, nil, nil, clock)

	// 1. Concurrent callers coalesce into ONE upstream call via singleflight
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := svc.GetQuotes(context.Background(), []model.InstrumentKey{btcKey, cedearKey}, nil, false)
			assert.NoError(t, err)
			assert.Len(t, res.Quotes, 2)
		}()
	}
	wg.Wait()
	assert.Equal(t, int32(1), provider.quoteCalls.Load())
	assert.Equal(t, int32(1), provider.fxCalls.Load())

	// 2. Cold instance (empty L1) hits shared L2 cache with ZERO upstream calls
	coldSvc := service.NewMarketDataService(provider, cache, nil, nil, clock)
	res, err := coldSvc.GetQuotes(context.Background(), []model.InstrumentKey{btcKey, cedearKey}, nil, false)
	require.NoError(t, err)
	assert.Equal(t, int32(1), provider.quoteCalls.Load())
	assert.Equal(t, int32(1), provider.fxCalls.Load())
	require.Len(t, res.Quotes, 2)
	// CEDEAR ARS (17,500) converts at CCL (1,750) = $10.00
	assert.Equal(t, "10", res.Quotes[1].PriceUsd.String())
	assert.Equal(t, model.FXRateCCL, *res.Quotes[1].FxRateUsed)

	// 3. After TTL expires AND upstream fails, stale cached values are served instead of failing
	now = now.Add(5 * time.Minute)
	provider.mu.Lock()
	provider.quoteErr = errors.New("upstream timeout")
	provider.fxErr = errors.New("dolarapi down")
	provider.mu.Unlock()

	staleFX, err := coldSvc.GetFXRates(context.Background(), false)
	require.NoError(t, err)
	assert.True(t, staleFX.Stale)
	assert.Equal(t, "1700", staleFX.Blue.Sell.String())

	staleRes, err := coldSvc.GetQuotes(context.Background(), []model.InstrumentKey{btcKey}, nil, false)
	require.NoError(t, err)
	require.Len(t, staleRes.Quotes, 1)
	assert.True(t, staleRes.Quotes[0].Stale)
	assert.Equal(t, "90000", staleRes.Quotes[0].Price.String())

	// 4. Cooldown prevents hammering upstream on immediate forceRefresh
	provider.mu.Lock()
	provider.quoteErr = nil
	provider.fxErr = nil
	provider.quotes[btcKey] = model.Quote{Key: btcKey, Price: decimal.NewFromInt(92000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now}
	provider.fx.UpdatedAt = now
	provider.mu.Unlock()

	fresh, err := coldSvc.GetQuotes(context.Background(), []model.InstrumentKey{btcKey}, nil, true)
	require.NoError(t, err)
	assert.Equal(t, "92000", fresh.Quotes[0].Price.String())
	callsBefore := provider.quoteCalls.Load()
	// Immediate second forceRefresh within 5s cooldown returns cached without another upstream call
	_, err = coldSvc.GetQuotes(context.Background(), []model.InstrumentKey{btcKey}, nil, true)
	require.NoError(t, err)
	assert.Equal(t, callsBefore, provider.quoteCalls.Load())
}

func TestMarketDataService_PortfolioQuotesOnlyQueriesHeldInstruments(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	userId := model.NewUserId(uuid.New())
	repo := newMockHoldingRepo()

	btcInst, _ := model.NewInstrument(model.AssetKindCrypto, "BTC", "", 0, nil)
	onInst, _ := model.NewInstrument(model.AssetKindArgON, "AEC3D", "", 0, nil)
	q1, q2 := decimal.NewFromFloat(0.5), decimal.NewFromInt(1000)

	// One manual holding + two MARKET holdings
	_, _ = repo.Save(context.Background(), model.Holding{
		Id: model.NewHoldingId(), UserId: userId, Name: "Cash", AssetClass: model.MustAssetClass("Cash"),
		Platform: model.MustPlatformName("Bank"), Value: model.MustMoneyFromFloat(500), PricingMode: model.PricingModeManual,
	})
	_, _ = repo.Save(context.Background(), model.Holding{
		Id: model.NewHoldingId(), UserId: userId, Name: "Bitcoin", AssetClass: model.MustAssetClass("Crypto"),
		Platform: model.MustPlatformName("Binance"), Value: model.ZeroMoney, PricingMode: model.PricingModeMarket,
		Quantity: &q1, Instrument: &btcInst,
	})
	_, _ = repo.Save(context.Background(), model.Holding{
		Id: model.NewHoldingId(), UserId: userId, Name: "ON YPF", AssetClass: model.MustAssetClass("Fixed Income"),
		Platform: model.MustPlatformName("PPI"), Value: model.ZeroMoney, PricingMode: model.PricingModeMarket,
		Quantity: &q2, Instrument: &onInst,
	})

	provider := &fakeMarketProvider{
		quotes: map[model.InstrumentKey]model.Quote{
			btcInst.Key(): {Key: btcInst.Key(), Price: decimal.NewFromInt(80000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now},
			onInst.Key():  {Key: onInst.Key(), Price: decimal.NewFromFloat(103.5), Currency: model.CurrencyUSD, Source: "data912", QuotedAt: now},
		},
		fx: model.FXRates{Mep: &model.FXRateQuote{Sell: decimal.NewFromInt(1650), UpdatedAt: now, Source: "dolarapi"}, UpdatedAt: now, Source: "dolarapi"},
	}

	svc := service.NewMarketDataService(provider, nil, repo, &fakePrefsRepo{}, func() time.Time { return now })
	pq, err := svc.GetPortfolioQuotes(context.Background(), userId, false)
	require.NoError(t, err)
	assert.Len(t, pq.Quotes, 2)
	assert.Empty(t, pq.Missing)
	assert.ElementsMatch(t, []model.InstrumentKey{btcInst.Key(), onInst.Key()}, provider.lastAsked)

	// Zero-overhead fast path when user only has manual holdings
	otherUser := model.NewUserId(uuid.New())
	manualOnly := []model.Holding{{Id: model.NewHoldingId(), UserId: otherUser, Value: model.MustMoneyFromFloat(100), PricingMode: model.PricingModeManual}}
	callsBefore := provider.quoteCalls.Load()
	out, err := svc.ValuateHoldings(context.Background(), otherUser, manualOnly)
	require.NoError(t, err)
	assert.Equal(t, callsBefore, provider.quoteCalls.Load())
	assert.Equal(t, 100.0, out[0].Value.Float64())
}

func TestHoldingService_CreateAndUpdateMarketHolding(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	userId := model.NewUserId(uuid.New())
	f := newLedgerFixture(clock)

	btcKey := model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: "BTC"}
	provider := &fakeMarketProvider{
		quotes: map[model.InstrumentKey]model.Quote{
			btcKey: {Key: btcKey, Price: decimal.NewFromInt(80000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now},
		},
	}
	marketSvc := service.NewMarketDataService(provider, nil, f.holdings, nil, clock)
	svc := f.holdingSvc.WithValuator(marketSvc)

	qty := 0.25
	created, err := svc.CreateHolding(context.Background(), inbound.CreateHoldingCommand{
		UserId:      userId,
		Name:        "Bitcoin",
		AssetClass:  "Crypto",
		Platform:    "Binance",
		PricingMode: "MARKET",
		Quantity:    &qty,
		Instrument:  &inbound.InstrumentInput{Kind: "CRYPTO", Symbol: "btc"},
	})
	require.NoError(t, err)
	assert.Equal(t, 20000.00, created.Value.Float64())
	require.NotNil(t, created.LiveQuote)
	assert.Equal(t, "binance", created.LiveQuote.Source)

	// Price rises to $100,000 -> GetAllHoldings reflects $25,000 live without adding movements
	now = now.Add(time.Minute)
	provider.mu.Lock()
	provider.quotes[btcKey] = model.Quote{Key: btcKey, Price: decimal.NewFromInt(100000), Currency: model.CurrencyUSD, Source: "binance", QuotedAt: now}
	provider.mu.Unlock()

	all, err := svc.GetAllHoldings(context.Background(), userId)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, 25000.00, all[0].Value.Float64())
	assert.Len(t, f.movements.movements, 1) // only the OPENING movement

	// Updating quantity to 0.50 updates value to $50,000 and records a movement
	newQty := 0.50
	updated, err := svc.UpdateHolding(context.Background(), inbound.UpdateHoldingCommand{
		UserId:            userId,
		Id:                created.Id,
		Quantity:          inbound.Change[float64]{Set: true, Value: &newQty},
		ValueChangeReason: "CASH_FLOW",
	})
	require.NoError(t, err)
	assert.Equal(t, 50000.00, updated.Value.Float64())
	assert.Len(t, f.movements.movements, 2)

	// Switching from MARKET back to MANUAL clears quantity/instrument cleanly
	manual := "MANUAL"
	switched, err := svc.UpdateHolding(context.Background(), inbound.UpdateHoldingCommand{
		UserId:      userId,
		Id:          created.Id,
		PricingMode: &manual,
	})
	require.NoError(t, err)
	assert.Equal(t, model.PricingModeManual, switched.EffectivePricingMode())
	assert.Nil(t, switched.Quantity)
	assert.Nil(t, switched.Instrument)

	// Unresolvable ticker with no fallback valueUsd returns MarketDataUnavailableError
	badQty := 10.0
	_, err = svc.CreateHolding(context.Background(), inbound.CreateHoldingCommand{
		UserId:      userId,
		Name:        "Ghost",
		AssetClass:  "Crypto",
		Platform:    "Binance",
		PricingMode: "MARKET",
		Quantity:    &badQty,
		Instrument:  &inbound.InstrumentInput{Kind: "CRYPTO", Symbol: "NOEXIST99"},
	})
	var unavailable appErrors.MarketDataUnavailableError
	assert.ErrorAs(t, err, &unavailable)
}
