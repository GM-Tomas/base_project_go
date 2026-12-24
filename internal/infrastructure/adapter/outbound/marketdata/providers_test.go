package marketdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixedClock() func() time.Time {
	t := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	return func() time.Time { return t }
}

func TestBinanceClient_BatchStablecoinsAndUnknownFallback(t *testing.T) {
	var allCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v3/ticker/price", r.URL.Path)
		syms := r.URL.Query().Get("symbols")
		if syms != "" && strings.Contains(syms, "UNKNOWNUSDT") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":-1121,"msg":"Invalid symbol."}`))
			return
		}
		if syms != "" {
			_, _ = w.Write([]byte(`[{"symbol":"BTCUSDT","price":"95000.50"},{"symbol":"ETHUSDT","price":"3400.25"}]`))
			return
		}
		allCalls.Add(1)
		_, _ = w.Write([]byte(`[{"symbol":"BTCUSDT","price":"95000.50"}]`))
	}))
	defer srv.Close()

	client := NewBinanceClient(srv.Client(), srv.URL, fixedClock())

	// Normal batch + stablecoin shortcut
	res, err := client.FetchCrypto(context.Background(), []string{"BTC", "ETH", "USDT"})
	require.NoError(t, err)
	assert.Equal(t, "95000.5", res["BTC"].Price.String())
	assert.Equal(t, "3400.25", res["ETH"].Price.String())
	assert.Equal(t, "1", res["USDT"].Price.String())
	assert.Equal(t, int32(0), allCalls.Load())

	// Batch containing an unknown symbol triggers fallback to full list so BTC still resolves
	res, err = client.FetchCrypto(context.Background(), []string{"BTC", "UNKNOWN"})
	require.NoError(t, err)
	assert.Equal(t, "95000.5", res["BTC"].Price.String())
	assert.NotContains(t, res, "UNKNOWN")
	assert.Equal(t, int32(1), allCalls.Load())
}

func TestCoinGeckoClient_CommonIDAndSearchFallback(t *testing.T) {
	var searchCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "demo-key", r.Header.Get("x-cg-demo-api-key"))
		switch r.URL.Path {
		case "/search":
			searchCalls.Add(1)
			_, _ = w.Write([]byte(`{"coins":[{"id":"rare-token","symbol":"RARE"}]}`))
		case "/simple/price":
			_, _ = w.Write([]byte(`{"bitcoin":{"usd":95100,"usd_24h_change":2.35},"rare-token":{"usd":1.23,"usd_24h_change":-0.5}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewCoinGeckoClient(srv.Client(), srv.URL, "demo-key", fixedClock())
	res, err := client.FetchCrypto(context.Background(), []string{"BTC", "RARE"})
	require.NoError(t, err)
	assert.Equal(t, "95100", res["BTC"].Price.String())
	assert.Equal(t, "1.23", res["RARE"].Price.String())
	require.NotNil(t, res["BTC"].ChangePct)
	assert.Equal(t, "2.35", res["BTC"].ChangePct.String())
	assert.Equal(t, int32(1), searchCalls.Load())

	// Second lookup reuses memoized search ID
	_, err = client.FetchCrypto(context.Background(), []string{"RARE"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), searchCalls.Load())
}

func TestDolarAPIAndCriptoYaClients(t *testing.T) {
	dolarSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/dolares", r.URL.Path)
		_, _ = w.Write([]byte(`[
			{"casa":"oficial","compra":1605,"venta":1655,"fechaActualizacion":"2026-12-24T11:05:00.000Z"},
			{"casa":"blue","compra":1685,"venta":1705,"fechaActualizacion":"2026-12-24T14:05:00.000Z"},
			{"casa":"bolsa","compra":1650.2,"venta":1650.2,"fechaActualizacion":"2026-12-24T14:05:00.000Z"},
			{"casa":"contadoconliqui","compra":1750,"venta":1755,"fechaActualizacion":"2026-12-24T14:05:00.000Z"},
			{"casa":"cripto","compra":1740,"venta":1752,"fechaActualizacion":"2026-12-24T14:05:00.000Z"},
			{"casa":"mayorista","compra":1625,"venta":1630,"fechaActualizacion":"2026-12-24T14:05:00.000Z"},
			{"casa":"tarjeta","compra":2086.5,"venta":2151.5,"fechaActualizacion":"2026-12-24T14:05:00.000Z"}
		]`))
	}))
	defer dolarSrv.Close()

	dolar := NewDolarAPIClient(dolarSrv.Client(), dolarSrv.URL, fixedClock())
	rates, err := dolar.FetchFXRates(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "dolarapi", rates.Source)
	assert.Equal(t, "1705", rates.Blue.Sell.String())
	assert.Equal(t, "1650.2", rates.Mep.Sell.String())
	assert.Equal(t, "1755", rates.Ccl.Sell.String())
	assert.Equal(t, "1752", rates.Cripto.Sell.String())
	assert.Equal(t, "1630", rates.Mayorista.Sell.String())
	assert.Equal(t, "2151.5", rates.Tarjeta.Sell.String())

	criptoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/dolar", r.URL.Path)
		_, _ = w.Write([]byte(`{
			"oficial":{"price":1655,"ask":1655,"bid":1605,"timestamp":1798121886},
			"blue":{"ask":1705,"bid":1685,"timestamp":1798121843},
			"cripto":{"usdt":{"ask":1750,"bid":1741,"timestamp":1798121867}},
			"mep":{"al30":{"24hs":{"price":1658.28,"timestamp":1798121870}}},
			"ccl":{"al30":{"24hs":{"price":1762.15,"timestamp":1798121870}}}
		}`))
	}))
	defer criptoSrv.Close()

	cy := NewCriptoYaClient(criptoSrv.Client(), criptoSrv.URL, fixedClock())
	fbRates, err := cy.FetchFXRates(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "criptoya", fbRates.Source)
	assert.Equal(t, "1705", fbRates.Blue.Sell.String())
	assert.Equal(t, "1658.28", fbRates.Mep.Sell.String())
	assert.Equal(t, "1762.15", fbRates.Ccl.Sell.String())
}

func TestData912Client_CurrencyInferenceAndCaching(t *testing.T) {
	var cedearCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live/arg_cedears":
			cedearCalls.Add(1)
			// AMD ends in 'D' even in ARS! AMDD is its USD variant.
			_, _ = w.Write([]byte(`[
				{"symbol":"AMD","c":22000.0,"pct_change":1.5},
				{"symbol":"AMDD","c":12.5,"pct_change":0.8},
				{"symbol":"AAPL","c":18500.0,"pct_change":0.4},
				{"symbol":"AAPLD","c":11.2,"pct_change":0.2}
			]`))
		case "/live/arg_corp":
			_, _ = w.Write([]byte(`[
				{"symbol":"AEC3O","c":170180.0,"pct_change":1.26},
				{"symbol":"AEC3D","c":103.0,"pct_change":0.0}
			]`))
		case "/live/usa_stocks":
			_, _ = w.Write([]byte(`[{"symbol":"NVDA","c":140.5}]`))
		case "/live/usa_adrs":
			_, _ = w.Write([]byte(`[{"symbol":"YPF","c":32.4}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewData912Client(srv.Client(), srv.URL, fixedClock())

	cedears, err := client.FetchKind(context.Background(), model.AssetKindCEDEAR, []string{"AMD", "AMDD", "AAPL", "AAPLD"})
	require.NoError(t, err)
	assert.Equal(t, model.CurrencyARS, cedears["AMD"].Currency)
	assert.Equal(t, model.CurrencyUSD, cedears["AMDD"].Currency)
	assert.Equal(t, model.CurrencyARS, cedears["AAPL"].Currency)
	assert.Equal(t, model.CurrencyUSD, cedears["AAPLD"].Currency)

	// Cached panel avoids second HTTP hit
	_, err = client.FetchKind(context.Background(), model.AssetKindCEDEAR, []string{"AAPL"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), cedearCalls.Load())

	ons, err := client.FetchKind(context.Background(), model.AssetKindArgON, []string{"AEC3O", "AEC3D"})
	require.NoError(t, err)
	assert.Equal(t, model.CurrencyARS, ons["AEC3O"].Currency)
	assert.Equal(t, model.CurrencyUSD, ons["AEC3D"].Currency)

	stocks, err := client.FetchKind(context.Background(), model.AssetKindStock, []string{"NVDA", "YPF"})
	require.NoError(t, err)
	assert.Equal(t, "140.5", stocks["NVDA"].Price.String())
	assert.Equal(t, "32.4", stocks["YPF"].Price.String())
}

func TestBYMADataClient_ArrayAndPaginatedPanels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "https://open.bymadata.com.ar", r.Header.Get("Origin"))
		switch r.URL.Path {
		case "/negociable-obligations":
			// Illiquid ON with trade=0 falls back to previousClosingPrice
			_, _ = w.Write([]byte(`[{"symbol":"A11LD","denominationCcy":"USD","trade":0,"previousClosingPrice":97.25,"imbalance":0}]`))
		case "/public-bonds":
			_, _ = w.Write([]byte(`{"content":{"page_count":1},"data":[{"symbol":"AL30D","denominationCcy":"USD","trade":68.5,"imbalance":0.015}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewBYMADataClient(srv.Client(), srv.URL, fixedClock())
	ons, err := client.FetchKind(context.Background(), model.AssetKindArgON, []string{"A11LD"})
	require.NoError(t, err)
	assert.Equal(t, "97.25", ons["A11LD"].Price.String())
	assert.Equal(t, model.CurrencyUSD, ons["A11LD"].Currency)

	bonds, err := client.FetchKind(context.Background(), model.AssetKindArgBond, []string{"AL30D"})
	require.NoError(t, err)
	assert.Equal(t, "68.5", bonds["AL30D"].Price.String())
	require.NotNil(t, bonds["AL30D"].ChangePct)
	assert.Equal(t, "1.5", bonds["AL30D"].ChangePct.String())
}

func TestAlpacaAndYahooClients(t *testing.T) {
	alpacaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "k", r.Header.Get("APCA-API-KEY-ID"))
		assert.Equal(t, "s", r.Header.Get("APCA-API-SECRET-KEY"))
		assert.Equal(t, "NVDA", r.URL.Query().Get("symbols")) // CSPX.L is skipped
		_, _ = w.Write([]byte(`{"NVDA":{"latestTrade":{"p":142.1,"t":"2026-12-24T14:00:00Z"},"prevDailyBar":{"c":140.0}}}`))
	}))
	defer alpacaSrv.Close()

	alpaca := NewAlpacaClient(alpacaSrv.Client(), alpacaSrv.URL, "k", "s", fixedClock())
	assert.True(t, alpaca.Enabled())
	us, err := alpaca.FetchUSStocks(context.Background(), []string{"NVDA", "CSPX.L"})
	require.NoError(t, err)
	assert.Equal(t, "142.1", us["NVDA"].Price.String())
	assert.NotContains(t, us, "CSPX.L")

	yahooSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/CSPX.L"):
			// Quoted in GBp (pence): 50000 GBp = 500 GBP * 1.25 = 625 USD
			_, _ = w.Write([]byte(`{"chart":{"result":[{"meta":{"currency":"GBp","symbol":"CSPX.L","regularMarketPrice":50000,"chartPreviousClose":49500,"regularMarketTime":1798120800}}]}}`))
		case strings.HasSuffix(r.URL.Path, "/GBPUSD=X"):
			_, _ = w.Write([]byte(`{"chart":{"result":[{"meta":{"currency":"USD","symbol":"GBPUSD=X","regularMarketPrice":1.25}}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer yahooSrv.Close()

	yahoo := NewYahooClient(yahooSrv.Client(), yahooSrv.URL, fixedClock())
	intl, err := yahoo.FetchStocks(context.Background(), []string{"CSPX.L"})
	require.NoError(t, err)
	assert.Equal(t, "625", intl["CSPX.L"].Price.String())
	assert.Equal(t, model.CurrencyUSD, intl["CSPX.L"].Currency)
}

func TestCompositeProvider_ParallelRoutingAndFallbacks(t *testing.T) {
	// Primary DolarAPI fails -> falls back to CriptoYa.
	// Primary Data912 fails -> falls back to BYMAData.
	// Primary Binance returns BTC, misses RARE -> CoinGecko resolves RARE.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()

	binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("symbols") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`[{"symbol":"BTCUSDT","price":"96000"}]`))
	}))
	defer binanceSrv.Close()

	cgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			_, _ = w.Write([]byte(`{"coins":[{"id":"rare-coin","symbol":"RARE"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"rare-coin":{"usd":2.5}}`))
	}))
	defer cgSrv.Close()

	criptoYaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"blue":{"ask":1700,"bid":1680},"mep":{"al30":{"24hs":{"price":1650}}},"ccl":{"al30":{"24hs":{"price":1750}}}}`))
	}))
	defer criptoYaSrv.Close()

	bymaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"symbol":"AAPL","denominationCcy":"ARS","trade":19000}]`))
	}))
	defer bymaSrv.Close()

	yahooSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"chart":{"result":[{"meta":{"currency":"USD","symbol":"MSFT","regularMarketPrice":450}}]}}`))
	}))
	defer yahooSrv.Close()

	p := &CompositeProvider{
		Binance:   NewBinanceClient(binanceSrv.Client(), binanceSrv.URL, fixedClock()),
		CoinGecko: NewCoinGeckoClient(cgSrv.Client(), cgSrv.URL, "", fixedClock()),
		DolarAPI:  NewDolarAPIClient(failSrv.Client(), failSrv.URL, fixedClock()),
		CriptoYa:  NewCriptoYaClient(criptoYaSrv.Client(), criptoYaSrv.URL, fixedClock()),
		Data912:   NewData912Client(failSrv.Client(), failSrv.URL, fixedClock()),
		BYMAData:  NewBYMADataClient(bymaSrv.Client(), bymaSrv.URL, fixedClock()),
		Yahoo:     NewYahooClient(yahooSrv.Client(), yahooSrv.URL, fixedClock()),
		clock:     fixedClock(),
	}

	rates, err := p.FetchFXRates(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "criptoya", rates.Source)
	assert.Equal(t, "1700", rates.Blue.Sell.String())

	keys := []model.InstrumentKey{
		{Kind: model.AssetKindCrypto, Symbol: "BTC"},
		{Kind: model.AssetKindCrypto, Symbol: "RARE"},
		{Kind: model.AssetKindCEDEAR, Symbol: "AAPL"},
		{Kind: model.AssetKindStock, Symbol: "MSFT"},
		{Kind: model.AssetKindFX, Symbol: "USD_BLUE"},
	}
	quotes, err := p.FetchQuotes(context.Background(), keys)
	require.NoError(t, err)
	assert.Equal(t, "96000", quotes[keys[0]].Price.String())
	assert.Equal(t, "binance", quotes[keys[0]].Source)
	assert.Equal(t, "2.5", quotes[keys[1]].Price.String())
	assert.Equal(t, "coingecko", quotes[keys[1]].Source)
	assert.Equal(t, "19000", quotes[keys[2]].Price.String())
	assert.Equal(t, "bymadata", quotes[keys[2]].Source)
	assert.Equal(t, "450", quotes[keys[3]].Price.String())
	assert.Equal(t, "yahoo", quotes[keys[3]].Source)
	assert.Equal(t, "1700", quotes[keys[4]].Price.String())
}
