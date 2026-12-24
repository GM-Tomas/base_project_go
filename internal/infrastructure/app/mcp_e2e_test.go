package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/app"
	mcpAdapter "github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/mcp"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/config"
	"github.com/google/uuid"
	"github.com/lestrrat-go/jwx/v2/jwt"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mcpBearerTransport struct {
	token string
	base  http.RoundTripper
}

func (t mcpBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if t.token != "" {
		clone.Header.Set("Authorization", "Bearer "+t.token)
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func connectMCPClient(t *testing.T, baseURL, token string) *sdkmcp.ClientSession {
	t.Helper()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "e2e-agent", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &sdkmcp.StreamableClientTransport{
		Endpoint:             baseURL + "/mcp",
		DisableStandaloneSSE: true,
		HTTPClient:           &http.Client{Transport: mcpBearerTransport{token: token}},
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func decodeStructured[T any](t *testing.T, res *sdkmcp.CallToolResult) T {
	t.Helper()
	require.False(t, res.IsError, "unexpected tool error: %+v", res.Content)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out T
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestMCP_EndToEndLifecycleAndMultiUserIsolation(t *testing.T) {
	e := newE2E(t, "")
	ts := httptest.NewServer(e.handler)
	defer ts.Close()

	// 1. Unauthenticated /mcp returns 401 with RFC 9728 WWW-Authenticate pointing to /.well-known/oauth-protected-resource/mcp
	unauthReq, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", nil)
	require.NoError(t, err)
	unauthRes, err := http.DefaultClient.Do(unauthReq)
	require.NoError(t, err)
	_ = unauthRes.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, unauthRes.StatusCode)
	assert.Contains(t, unauthRes.Header.Get("WWW-Authenticate"), ts.URL+mcpAdapter.WellKnownMCPProtectedResourcePath)

	metaRes, err := http.Get(ts.URL + mcpAdapter.WellKnownMCPProtectedResourcePath)
	require.NoError(t, err)
	defer metaRes.Body.Close()
	require.Equal(t, http.StatusOK, metaRes.StatusCode)
	var meta oauthex.ProtectedResourceMetadata
	require.NoError(t, json.NewDecoder(metaRes.Body).Decode(&meta))
	assert.Equal(t, ts.URL+"/mcp", meta.Resource)
	assert.Equal(t, []string{e2eIssuer}, meta.AuthorizationServers)

	// 2. Connect Alice and Bob over real Streamable HTTP with RS256-verified Supabase JWTs
	aliceID, bobID := uuid.New(), uuid.New()
	alice := connectMCPClient(t, ts.URL, e.token(aliceID, nil))
	bob := connectMCPClient(t, ts.URL, e.token(bobID, nil))
	ctx := context.Background()

	// 3. Batch create holdings for Alice (dryRun first, then commit)
	dryRes, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_holdings",
		Arguments: map[string]any{
			"dryRun": true,
			"items": []map[string]any{
				{"name": "S&P 500 ETF", "assetClass": "Index Fund", "platform": "IBKR", "valueUsd": 10000, "expectedReturnPct": 9.0},
				{"name": "Checking USD", "assetClass": "Cash", "platform": "Mercury", "valueUsd": 5000, "expectedReturnPct": 4.0},
			},
		},
	})
	require.NoError(t, err)
	dryOut := decodeStructured[mcpAdapter.CreateHoldingsOutput](t, dryRes)
	assert.True(t, dryOut.DryRun)
	assert.Equal(t, 15000.0, dryOut.AddedValueUsd)

	createRes, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_holdings",
		Arguments: map[string]any{
			"items": []map[string]any{
				{"name": "S&P 500 ETF", "assetClass": "Index Fund", "platform": "IBKR", "valueUsd": 10000, "expectedReturnPct": 9.0},
				{"name": "Checking USD", "assetClass": "Cash", "platform": "Mercury", "valueUsd": 5000, "expectedReturnPct": 4.0},
			},
		},
	})
	require.NoError(t, err)
	created := decodeStructured[mcpAdapter.CreateHoldingsOutput](t, createRes)
	require.Len(t, created.Created, 2)
	etfID := created.Created[0].Id
	cashID := created.Created[1].Id

	// Filtered list_holdings & set_expected_returns
	filteredCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "list_holdings",
		Arguments: map[string]any{"platform": "ibkr", "assetClass": "index fund"},
	})
	require.NoError(t, err)
	filtered := decodeStructured[mcpAdapter.HoldingsListOutput](t, filteredCall)
	require.Len(t, filtered.Items, 1)
	assert.Equal(t, 10000.0, filtered.TotalUsd)

	retCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "set_expected_returns",
		Arguments: map[string]any{
			"items": []map[string]any{
				{"holdingId": etfID, "expectedReturnPct": 10.5},
				{"holdingId": cashID, "clear": true},
			},
		},
	})
	require.NoError(t, err)
	retOut := decodeStructured[mcpAdapter.HoldingsListOutput](t, retCall)
	require.Len(t, retOut.Items, 2)
	assert.InDelta(t, 10.5, *retOut.Items[0].ExpectedReturnPct, 0.001)
	assert.Nil(t, retOut.Items[1].ExpectedReturnPct)

	// 4. Add a debt, update its terms, and pay part of it from Checking USD via record_movement
	debtRes, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_debt",
		Arguments: map[string]any{
			"name":              "Visa Card",
			"kind":              "CREDIT_CARD",
			"lender":            "Chase",
			"balanceUsd":        2000,
			"interestRatePct":   24.0,
			"monthlyPaymentUsd": 500,
			"dueDay":            15,
		},
	})
	require.NoError(t, err)
	debt := decodeStructured[dto.DebtResponse](t, debtRes)
	assert.Equal(t, 2000.0, debt.BalanceUsd)

	updDebtRes, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "update_debt",
		Arguments: map[string]any{
			"id":              debt.Id,
			"interestRatePct": 19.5,
			"clearDueDay":     true,
		},
	})
	require.NoError(t, err)
	updatedDebt := decodeStructured[dto.DebtResponse](t, updDebtRes)
	assert.InDelta(t, 19.5, *updatedDebt.InterestRatePct, 0.001)
	assert.Nil(t, updatedDebt.DueDay)

	payRes, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "record_movement",
		Arguments: map[string]any{
			"kind":          "DEBT_PAYMENT",
			"debtId":        debt.Id,
			"fromHoldingId": cashID,
			"amountUsd":     500,
			"occurredAt":    "2026-11-15",
			"note":          "Monthly card payment",
		},
	})
	require.NoError(t, err)
	payment := decodeStructured[dto.MovementResponse](t, payRes)
	assert.True(t, payment.Revertible)

	// Transfer from Checking USD to a brand-new destination holding with a fee
	txRes, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "record_movement",
		Arguments: map[string]any{
			"kind":          "TRANSFER",
			"fromHoldingId": cashID,
			"toNewHolding": map[string]any{
				"name":       "BTC Cold Wallet",
				"assetClass": "Crypto",
				"platform":   "Ledger",
			},
			"amountUsd": 1000,
			"feeUsd":    10,
		},
	})
	require.NoError(t, err)
	transfer := decodeStructured[dto.MovementResponse](t, txRes)
	require.NotNil(t, transfer.ToHolding)
	btcID := transfer.ToHolding.Id

	// List movements with cursor pagination
	page1Call, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "list_movements",
		Arguments: map[string]any{"limit": 2},
	})
	require.NoError(t, err)
	page1 := decodeStructured[dto.MovementListResponse](t, page1Call)
	require.Len(t, page1.Items, 2)
	require.NotNil(t, page1.NextCursor)

	page2Call, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "list_movements",
		Arguments: map[string]any{"limit": 2, "cursor": *page1.NextCursor},
	})
	require.NoError(t, err)
	page2 := decodeStructured[dto.MovementListResponse](t, page2Call)
	assert.NotEmpty(t, page2.Items)

	// 5. Update ETF holding with a market gain and verify portfolio overview & wealth://overview resource
	updRes, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "update_holding",
		Arguments: map[string]any{
			"id":                etfID,
			"valueUsd":          11000,
			"valueChangeReason": "MARKET",
			"note":              "Rally",
		},
	})
	require.NoError(t, err)
	updatedETF := decodeStructured[dto.HoldingResponse](t, updRes)
	assert.Equal(t, 11000.0, updatedETF.ValueUsd)

	overviewCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_portfolio_overview",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	overview := decodeStructured[mcpAdapter.PortfolioOverviewOutput](t, overviewCall)
	// Assets: 11000 (ETF) + 3500 (Cash: 5000 - 500 - 1000) + 990 (BTC: 1000 - 10 fee) = 15490; Debts: 1500; Net worth: 13990
	assert.Equal(t, 15490.0, overview.Summary.Assets.Usd)
	assert.Equal(t, 1500.0, overview.Summary.Debts.Usd)
	assert.Equal(t, 13990.0, overview.Summary.NetWorth.Usd)

	resRead, err := alice.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: mcpAdapter.OverviewResourceURI})
	require.NoError(t, err)
	assert.Contains(t, resRead.Contents[0].Text, "13990")

	// Summarize movements attributes +990 to investments (+1000 rally - 10 transfer fee)
	sumCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "summarize_movements",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	movSum := decodeStructured[dto.MovementsSummaryResponse](t, sumCall)
	assert.Equal(t, 990.0, movSum.NetWorthEffectUsd.Investments)

	// 6. Projections, manual + auto snapshots, asset classes, platform customization, and preferences
	projCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "project_wealth",
		Arguments: map[string]any{
			"monthlyContributionUsd": 1000,
			"years":                  10,
			"annualYieldPct":         8.0,
			"inflationPct":           2.5,
			"contributionGrowthPct":  3.0,
			"milestonesUsd":          []float64{50000, 100000},
		},
	})
	require.NoError(t, err)
	proj := decodeStructured[dto.ProjectionResponse](t, projCall)
	assert.Equal(t, 10, proj.Years)
	assert.Len(t, proj.Series, 11)
	assert.Len(t, proj.Milestones, 2)

	pastSnapCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_snapshot",
		Arguments: map[string]any{
			"capturedAt":    "2025-01-01",
			"totalValueUsd": 10000,
			"assetsUsd":     12000,
			"debtsUsd":      2000,
			"note":          "Start of 2025",
		},
	})
	require.NoError(t, err)
	pastSnap := decodeStructured[dto.SnapshotResponse](t, pastSnapCall)
	assert.Equal(t, "MANUAL", pastSnap.Source)

	liveSnapCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "create_snapshot",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	liveSnap := decodeStructured[dto.SnapshotResponse](t, liveSnapCall)
	assert.Equal(t, 13990.0, liveSnap.TotalValueUsd)

	snapsCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "list_snapshots",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	snaps := decodeStructured[mcpAdapter.SnapshotsListOutput](t, snapsCall)
	assert.Equal(t, 2, snaps.Count)

	delSnapCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "delete_snapshot",
		Arguments: map[string]any{"id": pastSnap.Id},
	})
	require.NoError(t, err)
	assert.False(t, delSnapCall.IsError)

	// Custom asset class lifecycle (create -> update -> delete)
	newClassCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_asset_class",
		Arguments: map[string]any{
			"name":              "Real Estate",
			"color":             "#228833",
			"liquid":            false,
			"expectedReturnPct": 6.0,
		},
	})
	require.NoError(t, err)
	newClass := decodeStructured[dto.AssetClassResponse](t, newClassCall)
	assert.Equal(t, "Real Estate", newClass.Name)

	updClassCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "update_asset_class",
		Arguments: map[string]any{
			"currentName":       "Real Estate",
			"expectedReturnPct": 7.0,
		},
	})
	require.NoError(t, err)
	updClass := decodeStructured[dto.AssetClassResponse](t, updClassCall)
	assert.InDelta(t, 7.0, *updClass.ExpectedReturnPct, 0.001)

	delClassCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "delete_asset_class",
		Arguments: map[string]any{"name": "Real Estate"},
	})
	require.NoError(t, err)
	assert.False(t, delClassCall.IsError)

	// Platform customization
	platCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "update_platform",
		Arguments: map[string]any{
			"currentName": "IBKR",
			"type":        "Broker",
			"avatarText":  "IB",
			"color":       "#d92b2b",
			"textColor":   "#ffffff",
		},
	})
	require.NoError(t, err)
	plat := decodeStructured[dto.PlatformResponse](t, platCall)
	assert.Equal(t, "Broker", plat.Type)

	// Preferences: get defaults, then partial update preserving untouched defaults
	defaultYears := model.DefaultPreferences().Estimate.Years
	getPrefCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_preferences",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	initialPrefs := decodeStructured[dto.PreferencesDocument](t, getPrefCall)
	assert.Equal(t, defaultYears, initialPrefs.Estimate.Years)

	prefCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "update_preferences",
		Arguments: map[string]any{
			"language":      "es",
			"defaultView":   "assets",
			"historyPeriod": "1Y",
			"autoSnapshot":  "MONTHLY",
		},
	})
	require.NoError(t, err)
	prefs := decodeStructured[dto.PreferencesDocument](t, prefCall)
	assert.Equal(t, "es", prefs.Language)
	assert.Equal(t, "assets", prefs.DefaultView)
	assert.Equal(t, defaultYears, prefs.Estimate.Years, "untouched preference fields keep their saved defaults")

	// 7. Strict multi-user isolation: Bob sees an empty portfolio and cannot touch Alice's records
	bobOverviewCall, err := bob.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_portfolio_overview",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	bobOverview := decodeStructured[mcpAdapter.PortfolioOverviewOutput](t, bobOverviewCall)
	assert.Equal(t, 0.0, bobOverview.Summary.NetWorth.Usd)
	assert.Empty(t, bobOverview.Holdings)
	assert.Empty(t, bobOverview.Debts)

	for _, attempt := range []struct {
		tool string
		id   string
	}{
		{"delete_holding", etfID},
		{"delete_debt", debt.Id},
		{"undo_movement", payment.Id},
		{"delete_snapshot", liveSnap.Id},
	} {
		bobRes, callErr := bob.CallTool(ctx, &sdkmcp.CallToolParams{
			Name:      attempt.tool,
			Arguments: map[string]any{"id": attempt.id},
		})
		require.NoError(t, callErr)
		assert.True(t, bobRes.IsError, attempt.tool)
		assert.Contains(t, bobRes.Content[0].(*sdkmcp.TextContent).Text, "not found", attempt.tool)
	}

	// 8. Undo Alice's debt payment, then delete remaining holding & debt
	undoCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "undo_movement",
		Arguments: map[string]any{"id": payment.Id},
	})
	require.NoError(t, err)
	assert.False(t, undoCall.IsError)

	debtsCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "list_debts",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	debtsOut := decodeStructured[mcpAdapter.DebtsListOutput](t, debtsCall)
	require.Len(t, debtsOut.Items, 1)
	assert.Equal(t, 2000.0, debtsOut.Items[0].BalanceUsd)

	delHoldingCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "delete_holding",
		Arguments: map[string]any{"id": btcID},
	})
	require.NoError(t, err)
	assert.False(t, delHoldingCall.IsError)

	delDebtCall, err := alice.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "delete_debt",
		Arguments: map[string]any{"id": debt.Id},
	})
	require.NoError(t, err)
	assert.False(t, delDebtCall.IsError)
}

func TestMCP_OAuthClientAllowlistIsolatesMCPFromWebTokens(t *testing.T) {
	e := newE2E(t, "")
	cfg := config.LoadConfig()
	cfg.MongoDBURI = os.Getenv("MONGO_TEST_URI")
	cfg.MongoDBName = e.dbName
	cfg.DevUserID = ""
	cfg.JWKSetURI = shared.jwks.URL
	cfg.AuthIssuer = e2eIssuer
	cfg.AuthAudience = "authenticated"
	cfg.MCPPublicURL = "https://api.base.wealth"
	cfg.MCPAllowedClientIDs = []string{"approved-mcp-client"}

	restrictedApp, err := app.BuildApp(context.Background(), cfg)
	require.NoError(t, err)
	defer restrictedApp.Cleanup()

	ts := httptest.NewServer(restrictedApp.Handler)
	defer ts.Close()

	userID := uuid.New()
	webToken := e.token(userID, nil)
	mcpOAuthToken := e.token(userID, func(b *jwt.Builder) *jwt.Builder {
		return b.Claim("client_id", "approved-mcp-client")
	})

	// 1. REST /api/v1/holdings still accepts the regular browser session token
	restReq, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/holdings", nil)
	require.NoError(t, err)
	restReq.Header.Set("Authorization", "Bearer "+webToken)
	restRes, err := http.DefaultClient.Do(restReq)
	require.NoError(t, err)
	_ = restRes.Body.Close()
	assert.Equal(t, http.StatusOK, restRes.StatusCode)

	// 2. /mcp rejects the browser session token (no approved client_id) with 401 + pinned WWW-Authenticate
	mcpWebReq, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", nil)
	require.NoError(t, err)
	mcpWebReq.Header.Set("Authorization", "Bearer "+webToken)
	mcpWebRes, err := http.DefaultClient.Do(mcpWebReq)
	require.NoError(t, err)
	_ = mcpWebRes.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, mcpWebRes.StatusCode)
	assert.Contains(t, mcpWebRes.Header.Get("WWW-Authenticate"), "https://api.base.wealth/.well-known/oauth-protected-resource/mcp")

	// 3. /mcp accepts the OAuth 2.1 token carrying the approved client_id
	session := connectMCPClient(t, ts.URL, mcpOAuthToken)
	res, err := session.CallTool(context.Background(), &sdkmcp.CallToolParams{
		Name:      "get_portfolio_overview",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	assert.False(t, res.IsError)
}
