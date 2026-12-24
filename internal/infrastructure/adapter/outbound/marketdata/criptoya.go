package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
)

const (
	defaultCriptoYaBaseURL = "https://criptoya.com"
	sourceCriptoYa         = "criptoya"
)

// CriptoYaClient fetches Argentine USD/ARS exchange rates as a fallback to DolarAPI.
type CriptoYaClient struct {
	baseURL string
	client  *http.Client
	clock   func() time.Time
}

func NewCriptoYaClient(client *http.Client, baseURL string, clock func() time.Time) *CriptoYaClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultCriptoYaBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &CriptoYaClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		clock:   clock,
	}
}

type criptoYaBidAsk struct {
	Price     *float64 `json:"price"`
	Ask       *float64 `json:"ask"`
	Bid       *float64 `json:"bid"`
	Timestamp int64    `json:"timestamp"`
}

type criptoYaBondPlazos struct {
	H24 criptoYaBidAsk `json:"24hs"`
	CI  criptoYaBidAsk `json:"ci"`
}

type criptoYaDolarPayload struct {
	Mayorista criptoYaBidAsk `json:"mayorista"`
	Oficial   criptoYaBidAsk `json:"oficial"`
	Tarjeta   criptoYaBidAsk `json:"tarjeta"`
	Blue      criptoYaBidAsk `json:"blue"`
	Cripto    struct {
		USDT criptoYaBidAsk `json:"usdt"`
		USDC criptoYaBidAsk `json:"usdc"`
		CCB  criptoYaBidAsk `json:"ccb"`
	} `json:"cripto"`
	MEP struct {
		AL30 criptoYaBondPlazos `json:"al30"`
		GD30 criptoYaBondPlazos `json:"gd30"`
	} `json:"mep"`
	CCL struct {
		AL30 criptoYaBondPlazos `json:"al30"`
		GD30 criptoYaBondPlazos `json:"gd30"`
	} `json:"ccl"`
}

func (c *CriptoYaClient) FetchFXRates(ctx context.Context) (model.FXRates, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/dolar", nil)
	if err != nil {
		return model.FXRates{}, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return model.FXRates{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return model.FXRates{}, fmt.Errorf("criptoya returned status %d", resp.StatusCode)
	}

	var p criptoYaDolarPayload
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return model.FXRates{}, err
	}

	now := c.clock()
	rates := model.FXRates{
		Blue:      criptoYaQuote(p.Blue, now),
		Oficial:   criptoYaQuote(p.Oficial, now),
		Mayorista: criptoYaQuote(p.Mayorista, now),
		Tarjeta:   criptoYaQuote(p.Tarjeta, now),
		Cripto:    firstNonNilFX(criptoYaQuote(p.Cripto.USDT, now), criptoYaQuote(p.Cripto.USDC, now), criptoYaQuote(p.Cripto.CCB, now)),
		Mep:       firstNonNilFX(criptoYaQuote(p.MEP.AL30.H24, now), criptoYaQuote(p.MEP.AL30.CI, now), criptoYaQuote(p.MEP.GD30.H24, now)),
		Ccl:       firstNonNilFX(criptoYaQuote(p.CCL.AL30.H24, now), criptoYaQuote(p.CCL.AL30.CI, now), criptoYaQuote(p.CCL.GD30.H24, now)),
		UpdatedAt: now,
		Source:    sourceCriptoYa,
	}
	if rates.Blue == nil && rates.Mep == nil && rates.Ccl == nil && rates.Oficial == nil {
		return model.FXRates{}, fmt.Errorf("criptoya returned no valid exchange rates")
	}
	return rates, nil
}

func criptoYaQuote(v criptoYaBidAsk, fallback time.Time) *model.FXRateQuote {
	at := fallback
	if v.Timestamp > 0 {
		at = time.Unix(v.Timestamp, 0).UTC()
	}
	buy := v.Bid
	sell := v.Ask
	if sell == nil && v.Price != nil {
		sell = v.Price
	}
	if buy == nil && v.Price != nil {
		buy = v.Price
	}
	q := buildFXQuote(buy, sell, at, sourceCriptoYa)
	if q == nil && v.Price != nil && *v.Price > 0 {
		px := decimal.NewFromFloat(*v.Price).Round(4)
		return &model.FXRateQuote{Buy: px, Sell: px, Mid: px, UpdatedAt: at, Source: sourceCriptoYa}
	}
	return q
}

func firstNonNilFX(items ...*model.FXRateQuote) *model.FXRateQuote {
	for _, item := range items {
		if item != nil {
			return item
		}
	}
	return nil
}
