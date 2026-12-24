package marketdata

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	"github.com/GM-Tomas/base_project_go/internal/parallel"
	"github.com/shopspring/decimal"
)

const (
	defaultHTTPTimeout = 5 * time.Second
	defaultUserAgent   = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: defaultHTTPTimeout}
}

// CompositeConfig wires the optional credentials and test overrides for CompositeProvider.
type CompositeConfig struct {
	AlpacaAPIKey    string
	AlpacaAPISecret string
	CoinGeckoAPIKey string
	HTTPClient      *http.Client
	Clock           func() time.Time
}

// CompositeProvider implements outbound.MarketDataProvider by fanning out ONLY the requested instrument
// keys in parallel to their primary and fallback upstream APIs:
//   - CRYPTO: Binance (data-api.binance.vision) -> fallback CoinGecko
//   - STOCK:  Alpaca IEX (when configured) -> Data912 usa_stocks/adrs -> Yahoo Finance (also handles non-US)
//   - BYMA (CEDEAR, ARG_ON, ARG_BOND, ARG_NOTE, ARG_STOCK): Data912 -> fallback BYMA Open Data
//   - FX:     DolarAPI -> fallback CriptoYa
type CompositeProvider struct {
	Binance   *BinanceClient
	CoinGecko *CoinGeckoClient
	DolarAPI  *DolarAPIClient
	CriptoYa  *CriptoYaClient
	Data912   *Data912Client
	BYMAData  *BYMADataClient
	Alpaca    *AlpacaClient
	Yahoo     *YahooClient
	clock     func() time.Time
}

func NewCompositeProvider(cfg CompositeConfig) *CompositeProvider {
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &CompositeProvider{
		Binance:   NewBinanceClient(cfg.HTTPClient, "", clock),
		CoinGecko: NewCoinGeckoClient(cfg.HTTPClient, "", cfg.CoinGeckoAPIKey, clock),
		DolarAPI:  NewDolarAPIClient(cfg.HTTPClient, "", clock),
		CriptoYa:  NewCriptoYaClient(cfg.HTTPClient, "", clock),
		Data912:   NewData912Client(cfg.HTTPClient, "", clock),
		BYMAData:  NewBYMADataClient(cfg.HTTPClient, "", clock),
		Alpaca:    NewAlpacaClient(cfg.HTTPClient, "", cfg.AlpacaAPIKey, cfg.AlpacaAPISecret, clock),
		Yahoo:     NewYahooClient(cfg.HTTPClient, "", clock),
		clock:     clock,
	}
}

var _ outbound.MarketDataProvider = (*CompositeProvider)(nil)

// FetchFXRates calls DolarAPI first and falls back to CriptoYa if DolarAPI fails.
func (p *CompositeProvider) FetchFXRates(ctx context.Context) (model.FXRates, error) {
	if p.DolarAPI != nil {
		rates, err := p.DolarAPI.FetchFXRates(ctx)
		if err == nil {
			return rates, nil
		}
		if p.CriptoYa != nil {
			if fb, fbErr := p.CriptoYa.FetchFXRates(ctx); fbErr == nil {
				return fb, nil
			}
		}
		return model.FXRates{}, err
	}
	if p.CriptoYa != nil {
		return p.CriptoYa.FetchFXRates(ctx)
	}
	return model.FXRates{}, fmt.Errorf("no FX provider configured")
}

// FetchQuotes groups requested keys by AssetKind and resolves each kind concurrently.
// A failure in one kind never cancels or discards quotes resolved for other kinds.
func (p *CompositeProvider) FetchQuotes(ctx context.Context, keys []model.InstrumentKey) (map[model.InstrumentKey]model.Quote, error) {
	result := make(map[model.InstrumentKey]model.Quote, len(keys))
	if len(keys) == 0 {
		return result, nil
	}

	byKind := make(map[model.AssetKind][]string)
	seen := make(map[model.InstrumentKey]bool, len(keys))
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		byKind[k.Kind] = append(byKind[k.Kind], k.Symbol)
	}

	var (
		mu       sync.Mutex
		firstErr error
	)
	merge := func(quotes map[string]model.Quote) {
		mu.Lock()
		for _, q := range quotes {
			result[q.Key] = q
		}
		mu.Unlock()
	}
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}

	tasks := make([]func(context.Context) error, 0, len(byKind))
	for kind, symbols := range byKind {
		kind, symbols := kind, symbols
		tasks = append(tasks, func(ctx context.Context) error {
			switch kind {
			case model.AssetKindCrypto:
				q, err := p.fetchCrypto(ctx, symbols)
				merge(q)
				recordErr(err)
			case model.AssetKindStock:
				q, err := p.fetchStocks(ctx, symbols)
				merge(q)
				recordErr(err)
			case model.AssetKindFX:
				q, err := p.fetchFXSymbols(ctx, symbols)
				merge(q)
				recordErr(err)
			default:
				if kind.IsBYMA() {
					q, err := p.fetchBYMA(ctx, kind, symbols)
					merge(q)
					recordErr(err)
				}
			}
			return nil
		})
	}
	_ = parallel.Run(ctx, tasks...)

	if len(result) == 0 && firstErr != nil {
		return result, firstErr
	}
	return result, nil
}

func (p *CompositeProvider) fetchCrypto(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	out := make(map[string]model.Quote, len(symbols))
	var firstErr error
	if p.Binance != nil {
		q, err := p.Binance.FetchCrypto(ctx, symbols)
		for k, v := range q {
			out[k] = v
		}
		if err != nil {
			firstErr = err
		}
	}
	missing := missingSymbols(symbols, out)
	if len(missing) > 0 && p.CoinGecko != nil {
		q, err := p.CoinGecko.FetchCrypto(ctx, missing)
		for k, v := range q {
			out[k] = v
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	return out, firstErr
}

func (p *CompositeProvider) fetchStocks(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	out := make(map[string]model.Quote, len(symbols))
	var firstErr error

	// 1. Alpaca real-time IEX batch (when credentials are configured) for US tickers.
	if p.Alpaca != nil && p.Alpaca.Enabled() {
		q, err := p.Alpaca.FetchUSStocks(ctx, symbols)
		for k, v := range q {
			out[k] = v
		}
		if err != nil {
			firstErr = err
		}
	}

	// 2. Data912 usa_stocks/usa_adrs for remaining plain US tickers (fast CDN batch, no API key).
	missing := missingSymbols(symbols, out)
	if len(missing) > 0 && p.Data912 != nil {
		q, err := p.Data912.FetchKind(ctx, model.AssetKindStock, missing)
		for k, v := range q {
			out[k] = v
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// 3. Yahoo Finance for international tickers (.L, .DE, .AS, .SA, .BA) and any remaining US tickers.
	missing = missingSymbols(symbols, out)
	if len(missing) > 0 && p.Yahoo != nil {
		q, err := p.Yahoo.FetchStocks(ctx, missing)
		for k, v := range q {
			out[k] = v
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if len(out) > 0 {
		return out, nil
	}
	return out, firstErr
}

func (p *CompositeProvider) fetchBYMA(ctx context.Context, kind model.AssetKind, symbols []string) (map[string]model.Quote, error) {
	out := make(map[string]model.Quote, len(symbols))
	var firstErr error
	if p.Data912 != nil {
		q, err := p.Data912.FetchKind(ctx, kind, symbols)
		for k, v := range q {
			out[k] = v
		}
		if err != nil {
			firstErr = err
		}
	}
	missing := missingSymbols(symbols, out)
	if len(missing) > 0 && p.BYMAData != nil {
		q, err := p.BYMAData.FetchKind(ctx, kind, missing)
		for k, v := range q {
			out[k] = v
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	return out, firstErr
}

func (p *CompositeProvider) fetchFXSymbols(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	now := p.clock()
	out := make(map[string]model.Quote, len(symbols))
	needFX := false
	for _, sym := range symbols {
		if sym == model.CurrencyUSD {
			out[sym] = model.Quote{
				Key:      model.InstrumentKey{Kind: model.AssetKindFX, Symbol: sym},
				Price:    decimal.NewFromInt(1),
				Currency: model.CurrencyUSD,
				Source:   "fixed",
				QuotedAt: now,
			}
		} else {
			needFX = true
		}
	}
	if !needFX {
		return out, nil
	}

	rates, err := p.FetchFXRates(ctx)
	if err != nil {
		return out, err
	}
	for _, sym := range symbols {
		if _, done := out[sym]; done {
			continue
		}
		if sym == model.CurrencyARS {
			out[sym] = model.Quote{
				Key:      model.InstrumentKey{Kind: model.AssetKindFX, Symbol: sym},
				Price:    decimal.NewFromInt(1),
				Currency: model.CurrencyARS,
				Source:   rates.Source,
				QuotedAt: rates.UpdatedAt,
			}
			continue
		}
		if q, ok := rates.QuoteForSymbol(sym); ok {
			out[sym] = model.Quote{
				Key:      model.InstrumentKey{Kind: model.AssetKindFX, Symbol: sym},
				Price:    q.Effective(),
				Currency: model.CurrencyARS,
				Source:   q.Source,
				QuotedAt: q.UpdatedAt,
			}
		}
	}
	return out, nil
}

func missingSymbols(requested []string, resolved map[string]model.Quote) []string {
	var missing []string
	for _, sym := range requested {
		if _, ok := resolved[sym]; !ok {
			missing = append(missing, sym)
		}
	}
	return missing
}
