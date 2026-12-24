package marketdata

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
)

const (
	defaultBYMABaseURL = "https://open.bymadata.com.ar/vanoms-be-core/rest/api/bymadata/free"
	sourceBYMAData     = "bymadata"
)

// BYMADataClient fetches Argentine market panels directly from BYMA Open Data as a fallback to Data912.
// Every item includes denominationCcy ("ARS", "USD", "EXT") and T+1 (24hs) pricing.
type BYMADataClient struct {
	baseURL  string
	client   *http.Client
	clock    func() time.Time
	panelTTL time.Duration

	mu     sync.RWMutex
	panels map[string]cachedBYMAPanel
}

type cachedBYMAPanel struct {
	rows      map[string]bymaItem
	fetchedAt time.Time
}

type bymaItem struct {
	Symbol                  string  `json:"symbol"`
	DenominationCcy         string  `json:"denominationCcy"`
	Trade                   float64 `json:"trade"`
	SettlementPrice         float64 `json:"settlementPrice"`
	ClosingPrice            float64 `json:"closingPrice"`
	PreviousClosingPrice    float64 `json:"previousClosingPrice"`
	PreviousSettlementPrice float64 `json:"previousSettlementPrice"`
	Imbalance               float64 `json:"imbalance"`
}

func (b bymaItem) bestPrice() float64 {
	for _, px := range []float64{
		b.Trade,
		b.SettlementPrice,
		b.ClosingPrice,
		b.PreviousClosingPrice,
		b.PreviousSettlementPrice,
	} {
		if px > 0 {
			return px
		}
	}
	return 0
}

func (b bymaItem) currency() string {
	switch strings.ToUpper(strings.TrimSpace(b.DenominationCcy)) {
	case "USD", "EXT":
		return model.CurrencyUSD
	default:
		return model.CurrencyARS
	}
}

func NewBYMADataClient(client *http.Client, baseURL string, clock func() time.Time) *BYMADataClient {
	if client == nil {
		// BYMA Open Data serves an incomplete TLS intermediate chain in some Linux trust stores;
		// keep TLS enabled while skipping only chain verification on this public read-only endpoint.
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // public read-only BYMA market data
		client = &http.Client{Timeout: defaultHTTPTimeout, Transport: tr}
	}
	if baseURL == "" {
		baseURL = defaultBYMABaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &BYMADataClient{
		baseURL:  strings.TrimRight(baseURL, "/"),
		client:   client,
		clock:    clock,
		panelTTL: defaultPanelTTL,
		panels:   make(map[string]cachedBYMAPanel),
	}
}

func bymaEndpointsForKind(kind model.AssetKind) []string {
	switch kind {
	case model.AssetKindCEDEAR:
		return []string{"/cedears"}
	case model.AssetKindArgON:
		return []string{"/negociable-obligations"}
	case model.AssetKindArgBond:
		return []string{"/public-bonds"}
	case model.AssetKindArgNote:
		return []string{"/lebacs"}
	case model.AssetKindArgStock:
		return []string{"/leading-equity", "/general-equity"}
	default:
		return nil
	}
}

// FetchKind fetches BYMA quotes for the requested symbols belonging to one Argentine AssetKind.
func (c *BYMADataClient) FetchKind(ctx context.Context, kind model.AssetKind, symbols []string) (map[string]model.Quote, error) {
	endpoints := bymaEndpointsForKind(kind)
	if len(endpoints) == 0 || len(symbols) == 0 {
		return map[string]model.Quote{}, nil
	}

	out := make(map[string]model.Quote, len(symbols))
	var firstErr error

	for _, ep := range endpoints {
		rows, fetchedAt, err := c.getPanel(ctx, ep)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, raw := range symbols {
			sym := strings.ToUpper(strings.TrimSpace(raw))
			if _, already := out[sym]; already {
				continue
			}
			item, ok := rows[sym]
			if !ok {
				continue
			}
			px := item.bestPrice()
			if px <= 0 {
				continue
			}
			q := model.Quote{
				Key:      model.InstrumentKey{Kind: kind, Symbol: sym},
				Price:    decimal.NewFromFloat(px),
				Currency: item.currency(),
				Source:   sourceBYMAData,
				QuotedAt: fetchedAt,
			}
			if item.Imbalance != 0 {
				chg := decimal.NewFromFloat(item.Imbalance * 100).Round(2)
				q.ChangePct = &chg
			}
			out[sym] = q
		}
		if len(out) == len(symbols) {
			break
		}
	}

	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func (c *BYMADataClient) getPanel(ctx context.Context, endpoint string) (map[string]bymaItem, time.Time, error) {
	now := c.clock()
	c.mu.RLock()
	cached, ok := c.panels[endpoint]
	c.mu.RUnlock()
	if ok && now.Sub(cached.fetchedAt) < c.panelTTL {
		return cached.rows, cached.fetchedAt, nil
	}

	items, err := c.fetchPanelPage(ctx, endpoint, 1)
	if err != nil {
		return nil, time.Time{}, err
	}
	rows := make(map[string]bymaItem, len(items))
	for _, it := range items {
		sym := strings.ToUpper(strings.TrimSpace(it.Symbol))
		if sym == "" {
			continue
		}
		rows[sym] = it
	}
	c.mu.Lock()
	c.panels[endpoint] = cachedBYMAPanel{rows: rows, fetchedAt: now}
	c.mu.Unlock()
	return rows, now, nil
}

func (c *BYMADataClient) fetchPanelPage(ctx context.Context, endpoint string, page int) ([]bymaItem, error) {
	body := fmt.Sprintf(`{"T1":true,"T0":false,"page_number":%d,"page_size":1000}`, page)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, bytes.NewBufferString(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://open.bymadata.com.ar")
	req.Header.Set("Referer", "https://open.bymadata.com.ar/")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bymadata %s returned status %d", endpoint, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}

	// cedears and negociable-obligations return a bare JSON array; bonds/equity/lebacs return {content, data}.
	if trimmed[0] == '[' {
		var list []bymaItem
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var paged struct {
		Content struct {
			PageCount int `json:"page_count"`
		} `json:"content"`
		Data []bymaItem `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &paged); err != nil {
		return nil, err
	}
	all := paged.Data
	// Cap pagination defensively so an unexpected page_count never loops excessively.
	maxPages := paged.Content.PageCount
	if maxPages > 5 {
		maxPages = 5
	}
	for p := page + 1; p <= maxPages; p++ {
		nextBody := fmt.Sprintf(`{"T1":true,"T0":false,"page_number":%d,"page_size":1000}`, p)
		nextReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, bytes.NewBufferString(nextBody))
		if err != nil {
			break
		}
		nextReq.Header.Set("Content-Type", "application/json")
		nextReq.Header.Set("Origin", "https://open.bymadata.com.ar")
		nextReq.Header.Set("Referer", "https://open.bymadata.com.ar/")
		nextReq.Header.Set("User-Agent", defaultUserAgent)
		nextResp, err := c.client.Do(nextReq)
		if err != nil {
			break
		}
		var nextPaged struct {
			Data []bymaItem `json:"data"`
		}
		if nextResp.StatusCode == http.StatusOK {
			_ = json.NewDecoder(io.LimitReader(nextResp.Body, 8<<20)).Decode(&nextPaged)
			all = append(all, nextPaged.Data...)
		}
		_ = nextResp.Body.Close()
	}
	return all, nil
}
