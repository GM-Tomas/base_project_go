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
	defaultDolarAPIBaseURL = "https://dolarapi.com"
	sourceDolarAPI         = "dolarapi"
)

// DolarAPIClient fetches Argentine USD/ARS exchange rates (Oficial, Blue, MEP/Bolsa, CCL, Cripto,
// Mayorista, Tarjeta) in a single CDN-cached HTTP call.
type DolarAPIClient struct {
	baseURL string
	client  *http.Client
	clock   func() time.Time
}

func NewDolarAPIClient(client *http.Client, baseURL string, clock func() time.Time) *DolarAPIClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultDolarAPIBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &DolarAPIClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		clock:   clock,
	}
}

type dolarAPIRow struct {
	Casa               string   `json:"casa"`
	Compra             *float64 `json:"compra"`
	Venta              *float64 `json:"venta"`
	FechaActualizacion string   `json:"fechaActualizacion"`
}

func (c *DolarAPIClient) FetchFXRates(ctx context.Context) (model.FXRates, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/dolares", nil)
	if err != nil {
		return model.FXRates{}, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return model.FXRates{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return model.FXRates{}, fmt.Errorf("dolarapi returned status %d", resp.StatusCode)
	}

	var rows []dolarAPIRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return model.FXRates{}, err
	}

	now := c.clock()
	rates := model.FXRates{UpdatedAt: now, Source: sourceDolarAPI}
	var latest time.Time
	found := 0

	for _, row := range rows {
		q := buildFXQuote(row.Compra, row.Venta, parseISOOrNow(row.FechaActualizacion, now), sourceDolarAPI)
		if q == nil {
			continue
		}
		if q.UpdatedAt.After(latest) {
			latest = q.UpdatedAt
		}
		switch strings.ToLower(strings.TrimSpace(row.Casa)) {
		case "blue":
			rates.Blue = q
			found++
		case "bolsa":
			rates.Mep = q
			found++
		case "contadoconliqui":
			rates.Ccl = q
			found++
		case "oficial":
			rates.Oficial = q
			found++
		case "cripto":
			rates.Cripto = q
			found++
		case "mayorista":
			rates.Mayorista = q
			found++
		case "tarjeta":
			rates.Tarjeta = q
			found++
		}
	}
	if found == 0 {
		return model.FXRates{}, fmt.Errorf("dolarapi returned no valid exchange rates")
	}
	if !latest.IsZero() {
		rates.UpdatedAt = latest
	}
	return rates, nil
}

func buildFXQuote(buy, sell *float64, updatedAt time.Time, source string) *model.FXRateQuote {
	var b, s decimal.Decimal
	if buy != nil && *buy > 0 {
		b = decimal.NewFromFloat(*buy).Round(4)
	}
	if sell != nil && *sell > 0 {
		s = decimal.NewFromFloat(*sell).Round(4)
	}
	if !b.IsPositive() && !s.IsPositive() {
		return nil
	}
	mid := s
	switch {
	case b.IsPositive() && s.IsPositive():
		mid = b.Add(s).DivRound(decimal.NewFromInt(2), 4)
	case b.IsPositive():
		mid = b
	}
	return &model.FXRateQuote{
		Buy:       b,
		Sell:      s,
		Mid:       mid,
		UpdatedAt: updatedAt,
		Source:    source,
	}
}

func parseISOOrNow(raw string, fallback time.Time) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); err == nil {
		return t.UTC()
	}
	return fallback
}
