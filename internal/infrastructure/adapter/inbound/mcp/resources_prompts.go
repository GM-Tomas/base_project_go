package mcp

import (
	"context"
	"encoding/json"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	OverviewResourceURI = "wealth://overview"
	GuideResourceURI    = "wealth://guide"
)

const domainGuideMarkdown = `# BASE Wealth Management — AI Agent Accounting Guide

## Core Principles
1. **Net Worth = Assets − Debts** (all figures in USD, rounded to 2 decimal places).
2. **Atomic Ledger**: Every change in a holding's value or a debt's balance is written in a single transaction together with a ledger movement so historical attribution ("why did my net worth change?") stays exact.

## Choosing the Right Operation
- **New asset(s) or statement import**: Call ` + "`get_portfolio_overview`" + ` first to avoid duplicating existing holdings. Use ` + "`create_holdings`" + ` (with ` + "`dryRun: true`" + ` first when importing multiple positions from a screenshot, PDF, or CSV).
  - For tradable market assets where you know the unit quantity (crypto ` + "`CRYPTO`" + `, US/global stocks or ETFs ` + "`STOCK`" + `, BYMA CEDEARs ` + "`CEDEAR`" + `, Argentine corporate bonds/ONs ` + "`ARG_ON`" + `, sovereign bonds ` + "`ARG_BOND`" + `, Treasury notes ` + "`ARG_NOTE`" + `, Argentine equities ` + "`ARG_STOCK`" + `, or ARS cash ` + "`FX`" + ` with symbol ` + "`ARS`" + `), set ` + "`pricingMode: \"MARKET\"`" + `, ` + "`quantity`" + `, and ` + "`instrument: { kind, symbol }`" + ` so the API values them in near real-time automatically (no manual ` + "`valueUsd`" + ` required; ONs/bonds/notes automatically divide by 100 nominal units).
  - For non-market assets (fixed USD bank cash, real estate, private investments), use ` + "`pricingMode: \"MANUAL\"`" + ` with ` + "`valueUsd`" + `.
- **Updating an existing asset's value or quantity**:
  - Market appreciation/depreciation, dividends, or yield -> ` + "`record_movement`" + ` (` + "`GAIN`" + ` / ` + "`LOSS`" + `) or ` + "`update_holding`" + ` with ` + "`valueChangeReason: \"MARKET\"`" + `.
  - Adding fresh savings or withdrawing money -> ` + "`record_movement`" + ` (` + "`DEPOSIT`" + ` / ` + "`WITHDRAWAL`" + `) or ` + "`update_holding`" + ` with ` + "`valueChangeReason: \"CASH_FLOW\"`" + `.
  - Fixing a typo or prior entry error -> ` + "`update_holding`" + ` with ` + "`valueChangeReason: \"CORRECTION\"`" + ` (records an ` + "`ADJUSTMENT`" + ` so performance and saving metrics are not distorted).
- **Moving money between accounts/brokers**: Use ` + "`record_movement`" + ` with ` + "`kind: \"TRANSFER\"`" + ` (` + "`fromHoldingId`" + ` -> ` + "`toHoldingId`" + ` or ` + "`toNewHolding`" + `, plus optional ` + "`feeUsd`" + `).
- **Paying a debt**:
  - Paid from a tracked cash/bank holding -> ` + "`record_movement`" + ` with ` + "`kind: \"DEBT_PAYMENT\"`" + `, ` + "`debtId`" + `, and ` + "`fromHoldingId`" + ` (reduces both the holding and the debt, leaving net worth unchanged).
  - Paid with external income not yet in a holding -> ` + "`record_movement`" + ` with ` + "`kind: \"DEBT_PAYMENT\"`" + ` and ` + "`debtId`" + ` only (increases net worth as saving).
- **Mistake recovery**: Use ` + "`undo_movement`" + ` on any revertible movement ID to invert its balance deltas cleanly.
`

func registerResourcesAndPrompts(server *sdkmcp.Server, deps Dependencies) {
	server.AddResource(&sdkmcp.Resource{
		URI:         OverviewResourceURI,
		Name:        "portfolio-overview",
		Title:       "Live Portfolio Overview",
		Description: "JSON snapshot of net worth summary, holdings, debts, asset classes, and platforms.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		overview, err := loadPortfolioOverview(ctx, deps, userId)
		if err != nil {
			return nil, toolError(ctx, err)
		}
		payload, err := json.MarshalIndent(overview, "", "  ")
		if err != nil {
			return nil, toolError(ctx, err)
		}
		return &sdkmcp.ReadResourceResult{
			Contents: []*sdkmcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "application/json",
				Text:     string(payload),
			}},
		}, nil
	})

	server.AddResource(&sdkmcp.Resource{
		URI:         GuideResourceURI,
		Name:        "accounting-guide",
		Title:       "BASE Wealth Accounting & Import Guide",
		Description: "Reference rules for recording holdings, debts, transfers, and ledger movements accurately.",
		MIMEType:    "text/markdown",
	}, func(_ context.Context, req *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
		return &sdkmcp.ReadResourceResult{
			Contents: []*sdkmcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "text/markdown",
				Text:     domainGuideMarkdown,
			}},
		}, nil
	})

	server.AddPrompt(&sdkmcp.Prompt{
		Name:        "portfolio_review",
		Title:       "Comprehensive Portfolio Review",
		Description: "Analyzes net worth, asset allocation, liquidity, expected return coverage, debt payoff, and long-term projections.",
	}, func(_ context.Context, _ *sdkmcp.GetPromptRequest) (*sdkmcp.GetPromptResult, error) {
		return &sdkmcp.GetPromptResult{
			Description: "Comprehensive BASE Wealth portfolio diagnosis",
			Messages: []*sdkmcp.PromptMessage{{
				Role: "user",
				Content: &sdkmcp.TextContent{
					Text: "Call get_portfolio_overview (and summarize_movements if there is recent activity) to review my current wealth. Provide a concise analysis covering: (1) net worth, asset allocation, and platform concentration, (2) liquidity ratio, (3) weighted expected annual return and any holdings missing expected returns, (4) debt payoff status and interest drag, and (5) actionable observations.",
				},
			}},
		}, nil
	})

	server.AddPrompt(&sdkmcp.Prompt{
		Name:        "import_statement",
		Title:       "Import Broker or Bank Statement",
		Description: "Guided workflow to extract holdings, debts, or movements from user-provided text, CSV, PDF, or screenshots and reconcile them safely.",
		Arguments: []*sdkmcp.PromptArgument{{
			Name:        "platform",
			Description: "Optional broker, bank, or wallet name being imported.",
			Required:    false,
		}},
	}, func(_ context.Context, req *sdkmcp.GetPromptRequest) (*sdkmcp.GetPromptResult, error) {
		platformHint := ""
		if p := req.Params.Arguments["platform"]; p != "" {
			platformHint = " for platform " + p
		}
		return &sdkmcp.GetPromptResult{
			Description: "Reconcile and import positions" + platformHint,
			Messages: []*sdkmcp.PromptMessage{{
				Role: "user",
				Content: &sdkmcp.TextContent{
					Text: "I want to import or reconcile my positions" + platformHint + ". First call get_portfolio_overview to check existing holdings, platforms, and asset classes. Compare the positions I provide against existing ones: propose create_holdings (using dryRun=true first, setting pricingMode=\"MARKET\" with quantity and instrument={kind, symbol} for tradable assets like crypto, stocks, CEDEARs, ONs, bonds, notes, or ARS cash, and MANUAL with valueUsd for fixed/non-market positions) for brand-new assets, and update_holding (confirming whether value or quantity differences are MARKET, CASH_FLOW, or CORRECTION) for existing ones. Show me the clear USD summary before executing writes.",
				},
			}},
		}, nil
	})
}
