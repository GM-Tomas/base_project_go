package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
)

const (
	defaultBinanceBaseURL = "https://data-api.binance.vision"
	sourceBinance         = "binance"
)

// usdStablecoins trade at ~$1 USD and don't have a {SYM}USDT pair (or USDTUSDT).
var usdStablecoins = map[string]bool{
	"USDT":  true,
	"USDC":  true,
	"DAI":   true,
	"BUSD":  true,
	"FDUSD": true,
	"TUSD":  true,
	"USDP":  true,
	"PYUSD": true,
}

// BinanceClient fetches live spot crypto prices in USD from Binance's public market-data-only endpoint
// (data-api.binance.vision, which works from US cloud regions like Vercel iad1 without HTTP 451 blocks).
type BinanceClient struct {
	baseURL string
	client  *http.Client
	clock   func() time.Time
}

func NewBinanceClient(client *http.Client, baseURL string, clock func() time.Time) *BinanceClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultBinanceBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &BinanceClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		clock:   clock,
	}
}

type binanceTicker struct {
	Symbol string `json:"symbol"`
	Price  string `json:"price"`
}

// FetchCrypto fetches quotes for the requested CRYPTO symbols in a single batch call.
// If any symbol isn't listed on Binance (HTTP 400), it automatically falls back to the full ticker list
// so valid symbols still resolve in one round trip and missing ones can be handled by CoinGecko.
func (c *BinanceClient) FetchCrypto(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	now := c.clock()
	out := make(map[string]model.Quote, len(symbols))
	if len(symbols) == 0 {
		return out, nil
	}

	pairToSym := make(map[string]string, len(symbols))
	pairs := make([]string, 0, len(symbols))
	for _, raw := range symbols {
		sym := strings.ToUpper(strings.TrimSpace(raw))
		if sym == "" {
			continue
		}
		if usdStablecoins[sym] {
			out[sym] = model.Quote{
				Key:      model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: sym},
				Price:    decimal.NewFromInt(1),
				Currency: model.CurrencyUSD,
				Source:   sourceBinance,
				QuotedAt: now,
			}
			continue
		}
		pair := sym + "USDT"
		if _, seen := pairToSym[pair]; !seen {
			pairToSym[pair] = sym
			pairs = append(pairs, pair)
		}
	}
	if len(pairs) == 0 {
		return out, nil
	}

	tickers, err := c.fetchBatch(ctx, pairs)
	if err != nil {
		// Binance returns 400 if even one symbol in ?symbols=[...] is unknown; fall back to all tickers.
		tickers, err = c.fetchAll(ctx)
		if err != nil {
			return out, err
		}
	}

	for _, t := range tickers {
		sym, wanted := pairToSym[t.Symbol]
		if !wanted {
			continue
		}
		px, err := decimal.NewFromString(t.Price)
		if err != nil || !px.IsPositive() {
			continue
		}
		out[sym] = model.Quote{
			Key:      model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: sym},
			Price:    px,
			Currency: model.CurrencyUSD,
			Source:   sourceBinance,
			QuotedAt: now,
		}
	}
	return out, nil
}

func (c *BinanceClient) fetchBatch(ctx context.Context, pairs []string) ([]binanceTicker, error) {
	encoded, err := json.Marshal(pairs)
	if err != nil {
		return nil, err
	}
	endpoint := c.baseURL + "/api/v3/ticker/price?symbols=" + url.QueryEscape(string(encoded))
	return c.getTickers(ctx, endpoint)
}

func (c *BinanceClient) fetchAll(ctx context.Context) ([]binanceTicker, error) {
	return c.getTickers(ctx, c.baseURL+"/api/v3/ticker/price")
}

func (c *BinanceClient) getTickers(ctx context.Context, endpoint string) ([]binanceTicker, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("binance returned status %d", resp.StatusCode)
	}
	var tickers []binanceTicker
	if err := json.NewDecoder(resp.Body).Decode(&tickers); err != nil {
		return nil, err
	}
	return tickers, nil
}
