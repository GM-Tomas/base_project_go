package service

import (
	"context"
	"fmt"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/GM-Tomas/base_project_go/internal/parallel"
	"github.com/shopspring/decimal"
)

var errHoldingsLimit = appErrors.NewLimitExceededError(fmt.Sprintf(
	"You can track up to %d holdings. Remove one to add another.", model.MaxHoldingsPerUser))

type Clock func() time.Time

func RealClock() time.Time {
	return time.Now().UTC()
}

// HoldingService adds, edits and removes holdings. Each change of value is recorded in the activity log in
// the same transaction: an OPENING when one is added, a CLOSING when it's removed, and what an edit of its
// value was (see model.ValueChangeReason).
//
// The holdings it answers with have their class's default return filled in (see
// model.Holding.EffectiveReturnPct), read in the same transaction as a change.
type HoldingService struct {
	tx            outbound.TransactionManager
	holdingRepo   outbound.HoldingRepository
	platformRepo  outbound.PlatformRepository
	classSettings outbound.AssetClassSettingsRepository
	valuator      outbound.HoldingValuator
	ledger        ledger
	clock         Clock
}

func NewHoldingService(
	tx outbound.TransactionManager,
	holdingRepo outbound.HoldingRepository,
	platformRepo outbound.PlatformRepository,
	classSettings outbound.AssetClassSettingsRepository,
	movementRepo outbound.MovementRepository,
	quotaRepo outbound.QuotaRepository,
	clock Clock,
) *HoldingService {
	if clock == nil {
		clock = RealClock
	}
	return &HoldingService{
		tx:            tx,
		holdingRepo:   holdingRepo,
		platformRepo:  platformRepo,
		classSettings: classSettings,
		ledger:        ledger{movements: movementRepo, quotas: quotaRepo},
		clock:         clock,
	}
}

// WithValuator attaches a live market valuator so MARKET holdings reflect near-real-time prices on read
// and are valued automatically on create/update.
func (s *HoldingService) WithValuator(v outbound.HoldingValuator) *HoldingService {
	s.valuator = v
	return s
}

var _ inbound.HoldingUseCase = (*HoldingService)(nil)

// GetAllHoldings reads the holdings and the classes' settings at once, then enriches any MARKET holdings
// with near-real-time quotes.
func (s *HoldingService) GetAllHoldings(
	ctx context.Context,
	userId model.UserId,
) ([]model.Holding, error) {
	var (
		holdings []model.Holding
		classes  model.Classes
	)
	err := parallel.Run(ctx,
		func(ctx context.Context) (err error) {
			holdings, err = s.holdingRepo.FindAll(ctx, userId)
			return err
		},
		func(ctx context.Context) (err error) {
			classes, err = s.classes(ctx, userId)
			return err
		},
	)
	if err != nil {
		return nil, err
	}
	holdings = withClassReturns(classes, holdings)
	if s.valuator != nil {
		holdings, err = s.valuator.ValuateHoldings(ctx, userId, holdings)
		if err != nil {
			return nil, err
		}
	}
	return holdings, nil
}

// classes is how the user set up their classes (only their default returns matter here).
func (s *HoldingService) classes(ctx context.Context, userId model.UserId) (model.Classes, error) {
	settings, err := s.classSettings.FindAll(ctx, userId)
	if err != nil {
		return model.Classes{}, err
	}
	return model.NewClasses(model.ClassDefaults{}, settings), nil
}

// CreateHolding validates everything before touching storage, then adds the holding and its OPENING in one
// transaction. The holdings cap is checked in it too, and the OPENING counts against the user's movements,
// which serializes concurrent creates: the cap is exact.
func (s *HoldingService) CreateHolding(
	ctx context.Context,
	command inbound.CreateHoldingCommand,
) (model.Holding, error) {
	now := s.clock()

	platform, err := model.NewPlatformName(command.Platform)
	if err != nil {
		return model.Holding{}, err
	}

	ac, err := model.NewAssetClass(command.AssetClass)
	if err != nil {
		return model.Holding{}, err
	}

	mode, err := model.ParsePricingMode(command.PricingMode)
	if err != nil {
		return model.Holding{}, err
	}

	moneyVal, err := model.NewMoneyFromFloat(command.ValueUsd)
	if err != nil {
		return model.Holding{}, err
	}

	holding, err := model.CreateHolding(command.UserId, command.Name, ac, platform, moneyVal, now)
	if err != nil {
		return model.Holding{}, err
	}
	holding.PricingMode = mode
	if holding.ExpectedReturnPct, err = expectedReturn(command.ExpectedReturnPct); err != nil {
		return model.Holding{}, err
	}

	if mode == model.PricingModeMarket {
		qty, inst, err := parseMarketFields(command.Quantity, command.Instrument)
		if err != nil {
			return model.Holding{}, err
		}
		holding.Quantity = &qty
		holding.Instrument = &inst
		// Resolve live price before entering the DB transaction so external network I/O never holds a tx open.
		if s.valuator != nil {
			valued, live, valErr := s.valuator.ValuateHolding(ctx, command.UserId, holding)
			if valErr != nil {
				return model.Holding{}, valErr
			}
			if !live && moneyVal.IsZero() && qty.IsPositive() {
				return model.Holding{}, appErrors.NewMarketDataUnavailableError(
					fmt.Sprintf("Could not resolve a live price for %s. Check the ticker/kind or provide an initial valueUsd fallback.", inst.Key().String()))
			}
			holding = valued
		}
	}

	liveQuote := holding.LiveQuote
	var saved model.Holding
	err = s.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := holdingsUnderCap(ctx, s.holdingRepo, command.UserId); err != nil {
			return err
		}
		h := holding
		// The spelling the user's holdings already use for this platform wins (matched case-insensitively).
		if h.Platform, err = s.platformRepo.Canonical(ctx, command.UserId, platform); err != nil {
			return err
		}
		if saved, err = s.holdingRepo.Save(ctx, h); err != nil {
			return err
		}
		if err := s.ledger.record(ctx, lifecycleMovement(model.MovementOpening, saved, now)); err != nil {
			return err
		}
		classes, err := s.classes(ctx, command.UserId)
		if err != nil {
			return err
		}
		saved = withClassReturns(classes, []model.Holding{saved})[0]
		saved.LiveQuote = liveQuote
		return nil
	})
	if err != nil {
		return model.Holding{}, err
	}
	return saved, nil
}

func parseMarketFields(qtyPtr *float64, instInput *inbound.InstrumentInput) (decimal.Decimal, model.Instrument, error) {
	if qtyPtr == nil {
		return decimal.Zero, model.Instrument{}, model.ErrQuantityRequired
	}
	if instInput == nil {
		return decimal.Zero, model.Instrument{}, model.ErrInstrumentRequired
	}
	qty, err := model.NewQuantityFromFloat(*qtyPtr)
	if err != nil {
		return decimal.Zero, model.Instrument{}, err
	}
	inst, err := parseInstrumentInput(*instInput)
	if err != nil {
		return decimal.Zero, model.Instrument{}, err
	}
	return qty, inst, nil
}

func parseInstrumentInput(in inbound.InstrumentInput) (model.Instrument, error) {
	var fxPtr *model.FXRateType
	if in.FxRate != nil && *in.FxRate != "" {
		r, err := model.ParseFXRateType(*in.FxRate)
		if err != nil {
			return model.Instrument{}, err
		}
		fxPtr = &r
	}
	return model.NewInstrument(model.AssetKind(in.Kind), in.Symbol, in.QuoteCurrency, in.PricingUnit, fxPtr)
}

// expectedReturn is a yearly return as sent (nil: none), checked.
func expectedReturn(sent *float64) (*decimal.Decimal, error) {
	if sent == nil {
		return nil, nil
	}
	pct, err := model.NewExpectedReturnPct(*sent)
	if err != nil {
		return nil, err
	}
	return &pct, nil
}

// lifecycleMovement is a holding being added (OPENING) or removed (CLOSING), with its value then.
func lifecycleMovement(kind model.MovementKind, h model.Holding, now time.Time) model.Movement {
	ref := model.RefOf(h)
	return model.Movement{
		Id: model.NewMovementId(), UserId: h.UserId, Kind: kind, OccurredAt: now,
		Amount: h.Value, Fee: model.ZeroMoney, Holding: &ref, CreatedAt: now,
	}
}

// UpdateHolding changes what the command sends, validated like CreateHolding before anything is read. A
// platform is spelled as the user's holdings already spell it, as when creating; one the holding leaves
// without holdings is gone (platforms are derived from holdings). A new value is recorded as a movement,
// computed against the value read in the same transaction (an edit from another device in between isn't
// lost). Sending what's already there writes nothing and keeps UpdatedAt.
func (s *HoldingService) UpdateHolding(
	ctx context.Context,
	command inbound.UpdateHoldingCommand,
) (model.Holding, error) {
	now := s.clock()
	var (
		name        *string
		assetClass  *model.AssetClass
		platform    *model.PlatformName
		value       *model.Money
		pricingMode *model.PricingMode
		newQty      *decimal.Decimal
		newInst     *model.Instrument
	)
	if command.Name != nil {
		n, err := model.NormalizeHoldingName(*command.Name)
		if err != nil {
			return model.Holding{}, err
		}
		name = &n
	}
	if command.AssetClass != nil {
		ac, err := model.NewAssetClass(*command.AssetClass)
		if err != nil {
			return model.Holding{}, err
		}
		assetClass = &ac
	}
	if command.Platform != nil {
		p, err := model.NewPlatformName(*command.Platform)
		if err != nil {
			return model.Holding{}, err
		}
		platform = &p
	}
	if command.ValueUsd != nil {
		v, err := model.NewMoneyFromFloat(*command.ValueUsd)
		if err != nil {
			return model.Holding{}, err
		}
		value = &v
	}
	if command.PricingMode != nil {
		m, err := model.ParsePricingMode(*command.PricingMode)
		if err != nil {
			return model.Holding{}, err
		}
		pricingMode = &m
	}
	if command.Quantity.Set && command.Quantity.Value != nil {
		q, err := model.NewQuantityFromFloat(*command.Quantity.Value)
		if err != nil {
			return model.Holding{}, err
		}
		newQty = &q
	}
	if command.Instrument.Set && command.Instrument.Value != nil {
		inst, err := parseInstrumentInput(*command.Instrument.Value)
		if err != nil {
			return model.Holding{}, err
		}
		newInst = &inst
	}
	newReturn, err := expectedReturn(command.ExpectedReturnPct.Value)
	if err != nil {
		return model.Holding{}, err
	}
	reason, err := model.ParseValueChangeReason(command.ValueChangeReason)
	if err != nil {
		return model.Holding{}, err
	}
	note, err := model.NormalizeNote(command.Note)
	if err != nil {
		return model.Holding{}, err
	}
	occurredAt := now
	if command.OccurredAt != nil {
		occurredAt = command.OccurredAt.UTC()
	}
	if err := model.CheckOccurredAt(occurredAt, now); err != nil {
		return model.Holding{}, err
	}

	// If market fields are changing, pre-resolve live value outside the DB transaction so external HTTP
	// calls never keep a MongoDB transaction open.
	var (
		preValued     *model.Holding
		preValuedLive bool
	)
	marketTouched := pricingMode != nil || command.Quantity.Set || command.Instrument.Set
	if marketTouched && s.valuator != nil {
		if existing, findErr := s.holdingRepo.FindById(ctx, command.UserId, command.Id); findErr == nil && existing != nil {
			candidate, candErr := applyMarketPatch(*existing, pricingMode, command.Quantity.Set, newQty, command.Instrument.Set, newInst)
			if candErr == nil && candidate.IsMarketPriced() {
				valued, live, valErr := s.valuator.ValuateHolding(ctx, command.UserId, candidate)
				if valErr == nil {
					preValued = &valued
					preValuedLive = live
				}
			}
		}
	}

	var result model.Holding
	err = s.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		classes, err := s.classes(ctx, command.UserId)
		if err != nil {
			return err
		}
		current, err := findHolding(ctx, s.holdingRepo, command.UserId, command.Id)
		if err != nil {
			return err
		}
		current = withClassReturns(classes, []model.Holding{current})[0]
		updated, err := applyMarketPatch(current, pricingMode, command.Quantity.Set, newQty, command.Instrument.Set, newInst)
		if err != nil {
			return err
		}
		if name != nil {
			updated.Name = *name
		}
		if assetClass != nil {
			updated.AssetClass = *assetClass
		}
		if value != nil {
			updated.Value = *value
		}
		if command.ExpectedReturnPct.Set {
			updated.ExpectedReturnPct = newReturn
		}
		if platform != nil {
			if updated.Platform, err = s.platformRepo.Canonical(ctx, command.UserId, *platform); err != nil {
				return err
			}
		}
		updated.ClassReturnPct = classes.ReturnPct(updated.AssetClass)

		marketChanged := updated.EffectivePricingMode() != current.EffectivePricingMode() ||
			!model.SameQuantity(updated.Quantity, current.Quantity) ||
			!model.SameInstrument(updated.Instrument, current.Instrument)

		if marketChanged && updated.IsMarketPriced() && value == nil && preValued != nil && preValuedLive &&
			model.SameQuantity(preValued.Quantity, updated.Quantity) &&
			model.SameInstrument(preValued.Instrument, updated.Instrument) {
			updated.Value = preValued.Value
			updated.LiveQuote = preValued.LiveQuote
		}

		valueChanged := updated.Value.Cmp(current.Value) != 0
		if !valueChanged && !marketChanged && updated.Name == current.Name && updated.AssetClass == current.AssetClass &&
			updated.Platform == current.Platform && model.SameReturn(updated.ExpectedReturnPct, current.ExpectedReturnPct) {
			result = current
			return nil
		}

		updated.UpdatedAt = now
		if err := updateHolding(ctx, s.holdingRepo, updated); err != nil {
			return err
		}
		result = updated
		if !valueChanged {
			return nil
		}
		ref := model.RefOf(updated)
		previous, next := current.Value, updated.Value
		delta := next.Amount().Sub(previous.Amount()).Abs()
		return s.ledger.record(ctx, model.Movement{
			Id: model.NewMovementId(), UserId: command.UserId, Kind: reason.KindFor(previous, next),
			OccurredAt: occurredAt, Amount: model.MustMoney(delta), Fee: model.ZeroMoney, Holding: &ref,
			PreviousValue: &previous, NewValue: &next, Note: note, CreatedAt: now,
		})
	})
	if err != nil {
		return model.Holding{}, err
	}
	if s.valuator != nil && result.IsMarketPriced() && result.LiveQuote == nil {
		if valued, _, valErr := s.valuator.ValuateHolding(ctx, command.UserId, result); valErr == nil {
			result = valued
		}
	}
	return result, nil
}

func applyMarketPatch(
	h model.Holding,
	mode *model.PricingMode,
	qtySet bool,
	newQty *decimal.Decimal,
	instSet bool,
	newInst *model.Instrument,
) (model.Holding, error) {
	targetMode := h.EffectivePricingMode()
	if mode != nil {
		targetMode = *mode
	}
	h.PricingMode = targetMode
	if targetMode == model.PricingModeManual {
		h.Quantity = nil
		h.Instrument = nil
		h.LiveQuote = nil
		return h, nil
	}
	if qtySet {
		h.Quantity = newQty
	}
	if instSet {
		h.Instrument = newInst
	}
	if h.Quantity == nil {
		return h, model.ErrQuantityRequired
	}
	if h.Instrument == nil {
		return h, model.ErrInstrumentRequired
	}
	return h, nil
}

func holdingNotFound(id model.HoldingId) error {
	return appErrors.NewResourceNotFoundError(fmt.Sprintf("Holding %s not found", id.String()))
}

// DeleteHolding removes the holding and records its CLOSING, with the value it had, in one transaction. Its
// movements stay in the activity log, naming it as it was.
func (s *HoldingService) DeleteHolding(
	ctx context.Context,
	userId model.UserId,
	id model.HoldingId,
) error {
	now := s.clock()
	return s.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		h, err := findHolding(ctx, s.holdingRepo, userId, id)
		if err != nil {
			return err
		}
		deleted, err := s.holdingRepo.DeleteById(ctx, userId, id)
		if err != nil {
			return err
		}
		if !deleted {
			return holdingNotFound(id)
		}
		return s.ledger.record(ctx, lifecycleMovement(model.MovementClosing, h, now))
	})
}

// SetExpectedReturns checks every return first, then sets them in one transaction against the holdings read
// in it: a holding that isn't the user's fails it all (404). Returns that don't change write nothing (their
// holding keeps its UpdatedAt); the result is each holding as it ends up, in the order asked.
func (s *HoldingService) SetExpectedReturns(
	ctx context.Context,
	userId model.UserId,
	items []inbound.ExpectedReturnItem,
) ([]model.Holding, error) {
	now := s.clock()
	returns := make([]*decimal.Decimal, len(items))
	for i, item := range items {
		pct, err := expectedReturn(item.ExpectedReturnPct)
		if err != nil {
			return nil, err
		}
		returns[i] = pct
	}

	var result []model.Holding
	err := s.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		classes, err := s.classes(ctx, userId)
		if err != nil {
			return err
		}
		holdings, err := s.holdingRepo.FindAll(ctx, userId)
		if err != nil {
			return err
		}
		holdings = withClassReturns(classes, holdings)
		byId := make(map[model.HoldingId]model.Holding, len(holdings))
		for _, h := range holdings {
			byId[h.Id] = h
		}
		changes := make(map[model.HoldingId]*decimal.Decimal)
		result = make([]model.Holding, len(items))
		for i, item := range items {
			h, ok := byId[item.HoldingId]
			if !ok {
				return holdingNotFound(item.HoldingId)
			}
			if !model.SameReturn(h.ExpectedReturnPct, returns[i]) {
				h.ExpectedReturnPct, h.UpdatedAt = returns[i], now
				byId[h.Id] = h
				changes[h.Id] = returns[i]
			}
		}
		// The same holding asked twice ends up as asked last.
		for i, item := range items {
			result[i] = byId[item.HoldingId]
		}
		if len(changes) == 0 {
			return nil
		}
		found, err := s.holdingRepo.SetExpectedReturns(ctx, userId, changes, now)
		if err != nil {
			return err
		}
		if found != len(changes) {
			return appErrors.NewResourceNotFoundError("Some of these holdings were removed meanwhile")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if s.valuator != nil {
		if valued, valErr := s.valuator.ValuateHoldings(ctx, userId, result); valErr == nil {
			result = valued
		}
	}
	return result, nil
}
