package mcp_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
	mcpAdapter "github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/mcp"
	"github.com/google/uuid"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubValidator struct {
	userId model.UserId
	err    error
}

func (s stubValidator) ValidateToken(_ context.Context, token string) (model.UserId, error) {
	if s.err != nil {
		return model.UserId{}, s.err
	}
	if token == "" {
		return model.UserId{}, middleware.ErrMissingToken
	}
	if token != "valid-token" {
		return model.UserId{}, errors.New("bad signature")
	}
	return s.userId, nil
}

type stubHoldings struct {
	list    []model.Holding
	created []inbound.CreateHoldingCommand
	err     error
}

func (s *stubHoldings) GetAllHoldings(context.Context, model.UserId) ([]model.Holding, error) {
	return s.list, s.err
}

func (s *stubHoldings) CreateHolding(_ context.Context, cmd inbound.CreateHoldingCommand) (model.Holding, error) {
	if s.err != nil {
		return model.Holding{}, s.err
	}
	s.created = append(s.created, cmd)
	ac, _ := model.NewAssetClass(cmd.AssetClass)
	pn, _ := model.NewPlatformName(cmd.Platform)
	val, _ := model.NewMoneyFromFloat(cmd.ValueUsd)
	h, _ := model.CreateHolding(cmd.UserId, cmd.Name, ac, pn, val, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	if cmd.ExpectedReturnPct != nil {
		pct, _ := model.NewExpectedReturnPct(*cmd.ExpectedReturnPct)
		h.ExpectedReturnPct = &pct
	}
	return h, nil
}

func (s *stubHoldings) UpdateHolding(_ context.Context, cmd inbound.UpdateHoldingCommand) (model.Holding, error) {
	if s.err != nil {
		return model.Holding{}, s.err
	}
	h, _ := model.CreateHolding(cmd.UserId, "Updated", model.MustAssetClass("Equity"), model.MustPlatformName("IBKR"), model.MustMoneyFromFloat(1500), time.Now().UTC())
	h.Id = cmd.Id
	return h, nil
}

func (s *stubHoldings) DeleteHolding(context.Context, model.UserId, model.HoldingId) error {
	return s.err
}

func (s *stubHoldings) SetExpectedReturns(context.Context, model.UserId, []inbound.ExpectedReturnItem) ([]model.Holding, error) {
	return s.list, s.err
}

type stubWealth struct {
	summary dto.WealthSummaryResponse
	err     error
}

func (s *stubWealth) GetSummary(context.Context, model.UserId) (dto.WealthSummaryResponse, error) {
	return s.summary, s.err
}

type stubDebts struct {
	list []inbound.DebtView
	err  error
}

func (s *stubDebts) GetDebts(context.Context, model.UserId) ([]inbound.DebtView, error) {
	return s.list, s.err
}
func (s *stubDebts) CreateDebt(_ context.Context, cmd inbound.CreateDebtCommand) (inbound.DebtView, error) {
	if s.err != nil {
		return inbound.DebtView{}, s.err
	}
	rate := decimal.NewFromFloat(18.5)
	pay := model.MustMoneyFromFloat(250)
	tot := model.MustMoneyFromFloat(120)
	return inbound.DebtView{
		Debt: model.Debt{
			Id: model.NewDebtId(), UserId: cmd.UserId, Name: cmd.Name, Lender: cmd.Lender,
			Kind: model.DebtCreditCard, Balance: model.MustMoneyFromFloat(cmd.BalanceUsd),
			InterestRatePct: &rate, MonthlyPayment: &pay, Notes: cmd.Notes,
		},
		Payoff: model.DebtPayoff{Status: model.PayoffOnTrack, TotalInterest: &tot},
	}, nil
}
func (s *stubDebts) UpdateDebt(_ context.Context, cmd inbound.UpdateDebtCommand) (inbound.DebtView, error) {
	if s.err != nil {
		return inbound.DebtView{}, s.err
	}
	return inbound.DebtView{
		Debt:   model.Debt{Id: cmd.Id, UserId: cmd.UserId, Name: "Updated Debt", Kind: model.DebtLoan, Balance: model.MustMoneyFromFloat(800)},
		Payoff: model.DebtPayoff{Status: model.PayoffNoPayment},
	}, nil
}
func (s *stubDebts) DeleteDebt(context.Context, model.UserId, model.DebtId) error { return s.err }

type stubMovements struct{ err error }

func (s *stubMovements) RecordMovement(_ context.Context, cmd inbound.RecordMovementCommand) (inbound.MovementView, error) {
	if s.err != nil {
		return inbound.MovementView{}, s.err
	}
	prev := model.MustMoneyFromFloat(100)
	next := model.MustMoneyFromFloat(200)
	href := &model.HoldingRef{Id: model.NewHoldingId(), Name: "ETF", Platform: model.MustPlatformName("IBKR"), AssetClass: model.MustAssetClass("Equity")}
	dref := &model.DebtRef{Id: model.NewDebtId(), Name: "Visa", Lender: "Chase"}
	return inbound.MovementView{
		Movement: model.Movement{
			Id: model.NewMovementId(), UserId: cmd.UserId, Kind: model.MovementTransfer,
			OccurredAt: time.Now().UTC(), CreatedAt: time.Now().UTC(),
			Amount: model.MustMoneyFromFloat(cmd.AmountUsd), Fee: model.MustMoneyFromFloat(cmd.FeeUsd),
			Holding: href, ToHolding: href, Debt: dref,
			PreviousValue: &prev, NewValue: &next, Note: cmd.Note,
		},
		HoldingExists: true, ToHoldingExists: true, DebtExists: true, Revertible: true,
	}, nil
}
func (s *stubMovements) SummarizeMovements(context.Context, model.UserId, *time.Time, *time.Time) (inbound.MovementsSummaryResult, error) {
	return inbound.MovementsSummaryResult{
		From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC),
		Summary: model.MovementsSummary{
			Totals: map[model.SummaryBucket]decimal.Decimal{model.BucketDeposit: decimal.NewFromInt(500)},
		},
	}, s.err
}
func (s *stubMovements) ListMovements(context.Context, model.UserId, inbound.MovementQuery) (inbound.MovementList, error) {
	if s.err != nil {
		return inbound.MovementList{}, s.err
	}
	now := time.Now().UTC()
	cur := model.MovementCursor{OccurredAt: now, CreatedAt: now, Id: model.NewMovementId()}
	return inbound.MovementList{
		Items: []inbound.MovementView{{
			Movement: model.Movement{Id: cur.Id, Kind: model.MovementGain, OccurredAt: now, CreatedAt: now, Amount: model.MustMoneyFromFloat(50)},
		}},
		Next: &cur,
	}, nil
}
func (s *stubMovements) RevertMovement(context.Context, model.UserId, model.MovementId) error {
	return s.err
}

type stubPlatforms struct{ err error }

func (s *stubPlatforms) GetAllPlatforms(context.Context, model.UserId) ([]model.Platform, error) {
	if s.err != nil {
		return nil, s.err
	}
	c, _ := model.NewColor("#112233")
	return []model.Platform{{Key: "ibkr", Name: model.MustPlatformName("IBKR"), Color: &c, Count: 1, Value: model.MustMoneyFromFloat(1000)}}, nil
}
func (s *stubPlatforms) UpdatePlatform(context.Context, inbound.UpdatePlatformCommand) (model.Platform, error) {
	if s.err != nil {
		return model.Platform{}, s.err
	}
	return model.Platform{Key: "ibkr", Name: model.MustPlatformName("IBKR"), Count: 1, Value: model.MustMoneyFromFloat(1000)}, nil
}

type stubAssetClasses struct{ err error }

func (s *stubAssetClasses) GetAvailableAssetClasses(context.Context, model.UserId) (inbound.AvailableAssetClasses, error) {
	if s.err != nil {
		return inbound.AvailableAssetClasses{}, s.err
	}
	ret := decimal.NewFromInt(8)
	return inbound.AvailableAssetClasses{
		Classes: []inbound.AssetClassView{{Name: model.MustAssetClass("Equity"), Liquid: true, ExpectedReturnPct: &ret, Value: model.MustMoneyFromFloat(1000)}},
	}, nil
}
func (s *stubAssetClasses) CreateAssetClass(_ context.Context, cmd inbound.CreateAssetClassCommand) (inbound.AssetClassView, error) {
	if s.err != nil {
		return inbound.AssetClassView{}, s.err
	}
	return inbound.AssetClassView{Name: model.MustAssetClass(cmd.Name), Liquid: true}, nil
}
func (s *stubAssetClasses) UpdateAssetClass(context.Context, inbound.UpdateAssetClassCommand) (inbound.AssetClassView, error) {
	if s.err != nil {
		return inbound.AssetClassView{}, s.err
	}
	return inbound.AssetClassView{Name: model.MustAssetClass("Equity"), Liquid: true}, nil
}
func (s *stubAssetClasses) DeleteAssetClass(context.Context, inbound.DeleteAssetClassCommand) error {
	return s.err
}

type stubSnapshots struct{ err error }

func (s *stubSnapshots) CreateSnapshot(context.Context, model.UserId) (model.NetWorthSnapshot, error) {
	if s.err != nil {
		return model.NetWorthSnapshot{}, s.err
	}
	return model.NetWorthSnapshot{Id: model.NewSnapshotId(), CapturedAt: time.Now().UTC(), TotalValue: model.NewSignedMoney(decimal.NewFromInt(1000)), Assets: model.MustMoneyFromFloat(1000)}, nil
}
func (s *stubSnapshots) CreateManualSnapshot(_ context.Context, cmd inbound.ManualSnapshotCommand) (model.NetWorthSnapshot, error) {
	if s.err != nil {
		return model.NetWorthSnapshot{}, s.err
	}
	return model.NetWorthSnapshot{Id: model.NewSnapshotId(), CapturedAt: cmd.CapturedAt, TotalValue: model.NewSignedMoney(decimal.NewFromFloat(cmd.TotalValueUsd)), Source: model.SnapshotManual, Note: cmd.Note}, nil
}
func (s *stubSnapshots) GetSnapshots(context.Context, model.UserId) ([]inbound.SnapshotWithChange, error) {
	if s.err != nil {
		return nil, s.err
	}
	chg := decimal.NewFromFloat(5.4)
	return []inbound.SnapshotWithChange{{
		Snapshot:              model.NetWorthSnapshot{Id: model.NewSnapshotId(), CapturedAt: time.Now().UTC(), TotalValue: model.NewSignedMoney(decimal.NewFromInt(1000))},
		ChangePctFromPrevious: &chg,
	}}, nil
}
func (s *stubSnapshots) DeleteSnapshot(context.Context, model.UserId, model.SnapshotId) error {
	return s.err
}

type stubProjections struct{ err error }

func (s *stubProjections) Project(context.Context, inbound.ProjectionRequest) (inbound.ProjectionResult, error) {
	py := decimal.NewFromInt(7)
	return inbound.ProjectionResult{
		Principal:           model.MustMoneyFromFloat(1000),
		Debts:               model.MustMoneyFromFloat(0),
		MonthlyContribution: model.MustMoneyFromFloat(100),
		AnnualYieldPct:      decimal.NewFromInt(8),
		YieldSource:         model.YieldCustom,
		PortfolioYieldPct:   &py,
		Years:               1,
		Series: []model.ProjectionPoint{{
			Year: 1, FutureValue: model.MustMoneyFromFloat(2200), TotalContributed: model.MustMoneyFromFloat(1200),
			InterestEarned: model.NewSignedMoney(decimal.NewFromInt(100)), DebtBalance: model.MustMoneyFromFloat(0),
			NetWorth: model.NewSignedMoney(decimal.NewFromInt(2200)), RealFutureValue: model.MustMoneyFromFloat(2100),
			RealNetWorth: model.NewSignedMoney(decimal.NewFromInt(2100)),
		}},
		Milestones: []model.Milestone{{Amount: model.MustMoneyFromFloat(5000), Status: model.MilestoneStatusOutOfHorizon}},
	}, s.err
}

type stubPreferences struct {
	prefs model.Preferences
	err   error
}

func (s *stubPreferences) GetPreferences(context.Context, model.UserId) (model.Preferences, error) {
	if s.err != nil {
		return model.Preferences{}, s.err
	}
	return s.prefs, nil
}
func (s *stubPreferences) ReplacePreferences(_ context.Context, _ model.UserId, _ inbound.PreferencesCommand) (model.Preferences, error) {
	return s.prefs, s.err
}

func newTestDeps() (mcpAdapter.Dependencies, *stubHoldings, *stubWealth) {
	uid := model.NewUserId(uuid.New())
	h1, _ := model.CreateHolding(uid, "VOO", model.MustAssetClass("Index Fund"), model.MustPlatformName("IBKR"), model.MustMoneyFromFloat(1000), time.Now().UTC())
	h2, _ := model.CreateHolding(uid, "Cash", model.MustAssetClass("Cash"), model.MustPlatformName("Mercury"), model.MustMoneyFromFloat(500), time.Now().UTC())
	h := &stubHoldings{list: []model.Holding{h1, h2}}
	w := &stubWealth{
		summary: dto.WealthSummaryResponse{
			NetWorth:     dto.NetWorthDTO{Usd: 1000},
			Assets:       dto.AssetsDTO{Usd: 1000},
			Liquidity:    dto.LiquidityDTO{LiquidAssetClasses: []string{"Cash"}},
			ByAssetClass: []dto.AssetClassBreakdown{},
			ByPlatform:   []dto.PlatformBreakdown{},
		},
	}
	return mcpAdapter.Dependencies{
		Wealth:       w,
		Holdings:     h,
		Debts:        &stubDebts{list: []inbound.DebtView{{Debt: model.Debt{Id: model.NewDebtId(), Name: "Visa", Kind: model.DebtCreditCard, Balance: model.MustMoneyFromFloat(500)}, Payoff: model.DebtPayoff{Status: model.PayoffNoPayment}}}},
		Movements:    &stubMovements{},
		Platforms:    &stubPlatforms{},
		AssetClasses: &stubAssetClasses{},
		Snapshots:    &stubSnapshots{},
		Projections:  &stubProjections{},
		Preferences:  &stubPreferences{prefs: model.DefaultPreferences()},
	}, h, w
}

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (b bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	base := b.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func TestProtectedResourceMetadataAndCORS(t *testing.T) {
	t.Parallel()
	handler := mcpAdapter.CorsMiddleware()(mcpAdapter.ProtectedResourceHandler("https://proj.supabase.co/auth/v1", ""))

	// Preflight OPTIONS from a browser-based MCP client/inspector
	optReq := httptest.NewRequest(http.MethodOptions, mcpAdapter.WellKnownMCPProtectedResourcePath, nil)
	optReq.Header.Set("Origin", "https://inspector.modelcontextprotocol.io")
	optReq.Header.Set("Access-Control-Request-Method", "POST")
	optReq.Header.Set("Access-Control-Request-Headers", "Authorization, Content-Type, MCP-Protocol-Version, Mcp-Method, Mcp-Name")
	optRec := httptest.NewRecorder()
	handler.ServeHTTP(optRec, optReq)
	assert.Equal(t, "*", optRec.Header().Get("Access-Control-Allow-Origin"))

	// Metadata discovery behind Vercel X-Forwarded-Proto
	req := httptest.NewRequest(http.MethodGet, mcpAdapter.WellKnownMCPProtectedResourcePath, nil)
	req.Host = "api.base.wealth"
	req.Header.Set("X-Forwarded-Proto", "http, https")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var meta oauthex.ProtectedResourceMetadata
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &meta))
	assert.Equal(t, "https://api.base.wealth/mcp", meta.Resource)
	assert.Equal(t, []string{"https://proj.supabase.co/auth/v1"}, meta.AuthorizationServers)
	assert.Equal(t, []string{"header"}, meta.BearerMethodsSupported)
	assert.Contains(t, meta.ScopesSupported, "openid")

	// Direct TLS request without X-Forwarded-Proto
	tlsReq := httptest.NewRequest(http.MethodGet, mcpAdapter.WellKnownProtectedResourcePath, nil)
	tlsReq.Host = "direct.base.wealth"
	tlsReq.TLS = &tls.ConnectionState{}
	tlsRec := httptest.NewRecorder()
	handler.ServeHTTP(tlsRec, tlsReq)
	require.NoError(t, json.Unmarshal(tlsRec.Body.Bytes(), &meta))
	assert.Equal(t, "https://direct.base.wealth/mcp", meta.Resource)

	// Host header sanitization guards against header injection & blank Host
	for _, host := range []string{"", "evil.com\"\r\nX-Injected: 1"} {
		badHostReq := httptest.NewRequest(http.MethodGet, mcpAdapter.WellKnownProtectedResourcePath, nil)
		badHostReq.Host = host
		badRec := httptest.NewRecorder()
		handler.ServeHTTP(badRec, badHostReq)
		require.NoError(t, json.Unmarshal(badRec.Body.Bytes(), &meta))
		assert.Equal(t, "http://localhost/mcp", meta.Resource)
	}

	// Pinned MCP_PUBLIC_URL overrides Host header completely
	pinnedHandler := mcpAdapter.ProtectedResourceHandler("https://proj.supabase.co/auth/v1", "https://pinned.base.wealth/")
	pinnedReq := httptest.NewRequest(http.MethodGet, mcpAdapter.WellKnownMCPProtectedResourcePath, nil)
	pinnedReq.Host = "untrusted-host.example.com"
	pinnedRec := httptest.NewRecorder()
	pinnedHandler.ServeHTTP(pinnedRec, pinnedReq)
	require.NoError(t, json.Unmarshal(pinnedRec.Body.Bytes(), &meta))
	assert.Equal(t, "https://pinned.base.wealth/mcp", meta.Resource)
}

func TestAuthMiddlewareChallenges(t *testing.T) {
	t.Parallel()
	userId, err := model.ParseUserId(uuid.NewString())
	require.NoError(t, err)

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := middleware.GetUserFromContext(r.Context())
		require.NoError(t, err)
		assert.Equal(t, userId, got)
		w.WriteHeader(http.StatusOK)
	})

	mw := mcpAdapter.AuthMiddleware(stubValidator{userId: userId}, "https://api.base.wealth/")(okHandler)

	// 1. Missing token (and browser Basic auth fallback) -> 401 with resource_metadata challenge
	for _, authHeader := range []string{"", "Basic ZG9jczpwYXNz"} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Equal(t, `Bearer resource_metadata="https://api.base.wealth/.well-known/oauth-protected-resource/mcp"`, rec.Header().Get("WWW-Authenticate"))
	}

	// 2. Invalid Bearer token -> 401 with invalid_token challenge
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer expired-or-forged")
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), `error="invalid_token"`)

	// 3. Unsupported auth scheme -> 401 with invalid_request
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Digest abc")
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), `error="invalid_request"`)

	// 4. JWKS signing keys unavailable -> 503 (never 401)
	unavailableMW := mcpAdapter.AuthMiddleware(stubValidator{err: middleware.ErrSigningKeysUnavailable}, "")(okHandler)
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rec = httptest.NewRecorder()
	unavailableMW.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Empty(t, rec.Header().Get("WWW-Authenticate"))

	// 5. Client hung up mid-verification -> 499
	goneCtx, cancel := context.WithCancel(context.Background())
	cancel()
	goneMW := mcpAdapter.AuthMiddleware(stubValidator{err: context.Canceled}, "")(okHandler)
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil).WithContext(goneCtx)
	req.Header.Set("Authorization", "Bearer valid-token")
	rec = httptest.NewRecorder()
	goneMW.ServeHTTP(rec, req)
	assert.Equal(t, 499, rec.Code)

	// 6. Valid Bearer token -> passes user into context
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestMCPServerCatalogValidationAndErrorTranslation(t *testing.T) {
	t.Parallel()
	userId, err := model.ParseUserId(uuid.NewString())
	require.NoError(t, err)

	deps, holdingsStub, wealthStub := newTestDeps()
	mcpServer := mcpAdapter.NewServer(deps)
	httpHandler := middleware.RequestIDMiddleware(
		mcpAdapter.AuthMiddleware(stubValidator{userId: userId}, "")(mcpAdapter.NewHTTPHandler(mcpServer)),
	)
	ts := httptest.NewServer(httpHandler)
	defer ts.Close()

	ctx := context.Background()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-agent", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:             ts.URL,
		DisableStandaloneSSE: true,
		HTTPClient:           &http.Client{Transport: bearerRoundTripper{token: "valid-token"}},
	}, nil)
	require.NoError(t, err)
	defer session.Close()

	// Catalog: 24 tools, all carrying annotations and object schemas
	toolsRes, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, toolsRes.Tools, 24)
	toolNames := make(map[string]*sdkmcp.Tool, len(toolsRes.Tools))
	for _, tool := range toolsRes.Tools {
		toolNames[tool.Name] = tool
		require.NotNil(t, tool.Annotations, tool.Name)
		require.NotNil(t, tool.InputSchema, tool.Name)
		require.NotNil(t, tool.OutputSchema, tool.Name)
	}
	assert.True(t, toolNames["get_portfolio_overview"].Annotations.ReadOnlyHint)
	assert.False(t, *toolNames["create_holdings"].Annotations.DestructiveHint)
	assert.True(t, *toolNames["delete_holding"].Annotations.DestructiveHint)

	// Resources: wealth://guide and wealth://overview
	resList, err := session.ListResources(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, resList.Resources, 2)

	guideRes, err := session.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: mcpAdapter.GuideResourceURI})
	require.NoError(t, err)
	require.Len(t, guideRes.Contents, 1)
	assert.Contains(t, guideRes.Contents[0].Text, "Net Worth = Assets")

	overviewRes, err := session.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: mcpAdapter.OverviewResourceURI})
	require.NoError(t, err)
	require.Len(t, overviewRes.Contents, 1)
	assert.Contains(t, overviewRes.Contents[0].Text, `"usd": 1000`)

	// Prompts: portfolio_review and import_statement
	promptsRes, err := session.ListPrompts(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, promptsRes.Prompts, 2)

	reviewPrompt, err := session.GetPrompt(ctx, &sdkmcp.GetPromptParams{Name: "portfolio_review"})
	require.NoError(t, err)
	require.Len(t, reviewPrompt.Messages, 1)

	importPrompt, err := session.GetPrompt(ctx, &sdkmcp.GetPromptParams{
		Name:      "import_statement",
		Arguments: map[string]string{"platform": "Interactive Brokers"},
	})
	require.NoError(t, err)
	assert.Contains(t, importPrompt.Description, "Interactive Brokers")

	// Batch dryRun: validates and sums without persisting
	dryCall, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_holdings",
		Arguments: map[string]any{
			"dryRun": true,
			"items": []map[string]any{
				{"name": "VOO", "assetClass": "Index Fund", "platform": "IBKR", "valueUsd": 1250.50, "expectedReturnPct": 9.5},
				{"name": "BTC", "assetClass": "Crypto", "platform": "Binance", "valueUsd": 749.50},
			},
		},
	})
	require.NoError(t, err)
	assert.False(t, dryCall.IsError)
	assert.Empty(t, holdingsStub.created)

	// Actual batch creation
	liveCall, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "create_holdings",
		Arguments: map[string]any{
			"items": []map[string]any{
				{"name": "VOO", "assetClass": "Index Fund", "platform": "IBKR", "valueUsd": 1250.50},
			},
		},
	})
	require.NoError(t, err)
	assert.False(t, liveCall.IsError)
	assert.Len(t, holdingsStub.created, 1)

	// Validation error cases across tools surface cleanly as IsError=true
	invalidCalls := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"create_holdings", map[string]any{"items": []any{}}, "at least 1 holding"},
		{"create_holdings", map[string]any{"items": []map[string]any{{"name": "", "assetClass": "", "platform": "", "valueUsd": -10, "expectedReturnPct": 500}}}, "items[0].valueUsd"},
		{"update_holding", map[string]any{"id": "not-a-uuid"}, "not found"},
		{"update_holding", map[string]any{"id": uuid.NewString(), "occurredAt": "bad-date", "valueUsd": -1, "expectedReturnPct": 5.0, "clearExpectedReturn": true}, "occurredAt"},
		{"set_expected_returns", map[string]any{"items": []map[string]any{{"holdingId": ""}, {"holdingId": "bad-id", "clear": true, "expectedReturnPct": 5.0}}}, "holdingId"},
		{"set_expected_returns", map[string]any{"items": []map[string]any{{"holdingId": "not-uuid", "clear": true}}}, "not found"},
		{"delete_holding", map[string]any{"id": "bad"}, "not found"},
		{"create_debt", map[string]any{"name": "Loan", "balanceUsd": -1, "interestRatePct": 300, "monthlyPaymentUsd": -5}, "balanceUsd"},
		{"update_debt", map[string]any{"id": "bad"}, "not found"},
		{"update_debt", map[string]any{"id": uuid.NewString(), "balanceUsd": -5, "occurredAt": "nope", "interestRatePct": 5.0, "clearInterestRate": true, "monthlyPaymentUsd": 10.0, "clearMonthlyPayment": true, "dueDay": 5, "clearDueDay": true}, "interestRatePct"},
		{"delete_debt", map[string]any{"id": "bad"}, "not found"},
		{"list_movements", map[string]any{"holdingId": "bad", "debtId": "bad", "kinds": []string{"NOPE"}, "from": "bad", "to": "bad", "limit": 999, "cursor": "bad"}, "holdingId"},
		{"summarize_movements", map[string]any{"from": "bad-date"}, "from"},
		{"record_movement", map[string]any{"kind": "GAIN", "amountUsd": 100, "holdingId": "bad-uuid"}, "not found"},
		{"record_movement", map[string]any{"kind": "DEBT_PAYMENT", "amountUsd": 100, "debtId": "bad-uuid"}, "not found"},
		{"record_movement", map[string]any{"kind": "GAIN", "amountUsd": 100, "occurredAt": "bad-date"}, "occurredAt"},
		{"undo_movement", map[string]any{"id": "bad"}, "not found"},
		{"project_wealth", map[string]any{"monthlyContributionUsd": -10, "years": 0, "annualYieldPct": 200, "inflationPct": 90, "contributionGrowthPct": -1, "milestonesUsd": []float64{-5}}, "years"},
		{"create_snapshot", map[string]any{"note": "missing date and total"}, "capturedAt"},
		{"create_snapshot", map[string]any{"capturedAt": "bad-date", "assetsUsd": -1, "debtsUsd": -1}, "capturedAt"},
		{"delete_snapshot", map[string]any{"id": "bad"}, "not found"},
		{"update_asset_class", map[string]any{"currentName": "   "}, "not found"},
		{"delete_asset_class", map[string]any{"name": "   "}, "not found"},
		{"update_platform", map[string]any{"currentName": "   "}, "not found"},
	}
	for _, tc := range invalidCalls {
		res, callErr := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		require.NoError(t, callErr, tc.tool)
		assert.True(t, res.IsError, tc.tool)
		assert.Contains(t, res.Content[0].(*sdkmcp.TextContent).Text, tc.want, tc.tool)
	}

	// Domain & application error types translate cleanly; unexpected DB errors are redacted behind traceId
	domainErrors := []struct {
		err  error
		want string
	}{
		{appErrors.NewDuplicateResourceError("already exists"), "already exists"},
		{appErrors.NewResourceInUseError("class in use"), "class in use"},
		{appErrors.NewConflictError("platform-exists", "Binance already exists"), "[platform-exists] Binance already exists"},
		{appErrors.NewLimitExceededError("quota reached"), "quota reached"},
		{appErrors.NewInsufficientBalanceError("below zero"), "below zero"},
		{appErrors.NewNotRevertibleError("cannot undo"), "cannot undo"},
		{appErrors.NewTransactionsUnavailableError("replica set required"), "replica set required"},
		{model.ErrBlankLabel, model.ErrBlankLabel.Error()},
	}
	for _, de := range domainErrors {
		wealthStub.err = de.err
		res, callErr := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "get_portfolio_overview", Arguments: map[string]any{}})
		require.NoError(t, callErr)
		assert.True(t, res.IsError)
		assert.Equal(t, de.want, res.Content[0].(*sdkmcp.TextContent).Text)
	}

	wealthStub.err = errors.New("mongodb://secret-credentials@internal-host:27017 connection reset")
	redactedCall, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "get_portfolio_overview",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	assert.True(t, redactedCall.IsError)
	errText := redactedCall.Content[0].(*sdkmcp.TextContent).Text
	assert.Contains(t, errText, "an unexpected internal error occurred")
	assert.Contains(t, errText, "traceId=")
	assert.NotContains(t, errText, "secret-credentials")
}

func TestMCPAllToolsHappyPaths(t *testing.T) {
	t.Parallel()
	userId, err := model.ParseUserId(uuid.NewString())
	require.NoError(t, err)

	deps, holdingsStub, _ := newTestDeps()
	mcpServer := mcpAdapter.NewServer(deps)
	ts := httptest.NewServer(middleware.RequestIDMiddleware(
		mcpAdapter.AuthMiddleware(stubValidator{userId: userId}, "")(mcpAdapter.NewHTTPHandler(mcpServer)),
	))
	defer ts.Close()

	ctx := context.Background()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "happy-agent", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:             ts.URL,
		DisableStandaloneSSE: true,
		HTTPClient:           &http.Client{Transport: bearerRoundTripper{token: "valid-token"}},
	}, nil)
	require.NoError(t, err)
	defer session.Close()

	id1 := holdingsStub.list[0].Id.String()
	id2 := holdingsStub.list[1].Id.String()
	anyUUID := uuid.NewString()

	calls := []struct {
		tool string
		args map[string]any
	}{
		{"get_portfolio_overview", map[string]any{}},
		{"list_holdings", map[string]any{"platform": "IBKR", "assetClass": "Index Fund"}},
		{"update_holding", map[string]any{"id": id1, "valueUsd": 2000, "valueChangeReason": "MARKET", "occurredAt": "2026-11-01", "expectedReturnPct": 8.5}},
		{"update_holding", map[string]any{"id": id1, "clearExpectedReturn": true}},
		{"set_expected_returns", map[string]any{"items": []map[string]any{{"holdingId": id1, "expectedReturnPct": 9.0}, {"holdingId": id2, "clear": true}}}},
		{"delete_holding", map[string]any{"id": id1}},
		{"list_debts", map[string]any{}},
		{"create_debt", map[string]any{"name": "Card", "kind": "CREDIT_CARD", "lender": "Chase", "balanceUsd": 400, "interestRatePct": 18.0, "monthlyPaymentUsd": 100, "dueDay": 10, "notes": "note"}},
		{"update_debt", map[string]any{"id": anyUUID, "balanceUsd": 300, "occurredAt": "2026-11-02T10:00:00Z", "interestRatePct": 15.0, "monthlyPaymentUsd": 90, "dueDay": 5}},
		{"update_debt", map[string]any{"id": anyUUID, "clearInterestRate": true, "clearMonthlyPayment": true, "clearDueDay": true}},
		{"delete_debt", map[string]any{"id": anyUUID}},
		{"summarize_movements", map[string]any{"from": "2026-01-01", "to": "2026-12-31"}},
		{"record_movement", map[string]any{"kind": "TRANSFER", "amountUsd": 100, "feeUsd": 1, "fromHoldingId": id1, "toNewHolding": map[string]any{"name": "BTC", "assetClass": "Crypto", "platform": "Ledger"}, "debtId": anyUUID, "occurredAt": "2026-11-10", "note": "tx"}},
		{"undo_movement", map[string]any{"id": anyUUID}},
		{"project_wealth", map[string]any{"monthlyContributionUsd": 500, "years": 5, "annualYieldPct": 7.5, "milestonesUsd": []float64{10000}, "inflationPct": 2.0, "contributionGrowthPct": 1.0}},
		{"list_snapshots", map[string]any{}},
		{"create_snapshot", map[string]any{}},
		{"create_snapshot", map[string]any{"capturedAt": "2025-06-01", "totalValueUsd": 5000, "assetsUsd": 6000, "debtsUsd": 1000, "note": "mid-year"}},
		{"delete_snapshot", map[string]any{"id": anyUUID}},
		{"create_asset_class", map[string]any{"name": "Gold", "color": "#ffcc00", "liquid": true, "expectedReturnPct": 4.0}},
		{"update_asset_class", map[string]any{"currentName": "Equity", "color": "#112233", "liquid": true, "expectedReturnPct": 9.0}},
		{"update_asset_class", map[string]any{"currentName": "Equity", "clearColor": true, "resetLiquid": true, "clearExpectedReturn": true}},
		{"delete_asset_class", map[string]any{"name": "Equity", "moveTo": "Cash"}},
		{"update_platform", map[string]any{"currentName": "IBKR", "type": "Broker", "avatarText": "IB", "color": "#112233", "textColor": "#ffffff"}},
		{"update_platform", map[string]any{"currentName": "IBKR", "clearType": true, "clearAvatarText": true, "clearColor": true, "clearTextColor": true}},
		{"get_preferences", map[string]any{}},
		{"update_preferences", map[string]any{"contributionUsd": 800, "years": 15, "yieldMode": "CUSTOM", "customYieldPct": 8.0, "milestonesUsd": []float64{100000}, "inflationPct": 3.0, "contributionGrowthPct": 2.0, "autoSnapshot": "MONTHLY", "defaultView": "dashboard", "historyPeriod": "YTD", "language": "es"}},
	}

	for _, tc := range calls {
		res, callErr := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		require.NoError(t, callErr, tc.tool)
		assert.False(t, res.IsError, "%s failed: %+v", tc.tool, res.Content)
	}

	// Verify list_movements with filters and returned cursor round-trip
	mov1, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "list_movements",
		Arguments: map[string]any{"holdingId": id1, "debtId": anyUUID, "kinds": []string{"GAIN"}, "from": "2026-01-01", "to": "2026-12-31", "limit": 10},
	})
	require.NoError(t, err)
	assert.False(t, mov1.IsError)
	raw, _ := json.Marshal(mov1.StructuredContent)
	var listOut dto.MovementListResponse
	require.NoError(t, json.Unmarshal(raw, &listOut))
	require.NotNil(t, listOut.NextCursor)

	mov2, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "list_movements",
		Arguments: map[string]any{"cursor": *listOut.NextCursor},
	})
	require.NoError(t, err)
	assert.False(t, mov2.IsError)
}
