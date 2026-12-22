package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/shopspring/decimal"
)

const quantityPlaces = 6

var one = decimal.NewFromInt(1)

type Config struct {
	Cash             decimal.Decimal `json:"cash"`
	MaxPosition      decimal.Decimal `json:"max_position"`
	MinOrder         decimal.Decimal `json:"min_order"`
	FeeRate          decimal.Decimal `json:"fee_rate"`
	SlippageRate     decimal.Decimal `json:"slippage_rate"`
	StopLoss         decimal.Decimal `json:"stop_loss"`
	TakeProfit       decimal.Decimal `json:"take_profit"`
	TrailingStop     decimal.Decimal `json:"trailing_stop"`
	MaxDrawdown      decimal.Decimal `json:"max_drawdown"`
	MaxEntriesPerDay int             `json:"max_entries_per_day"`
}

func (c Config) Validate() error {
	if !c.Cash.IsPositive() || !c.MaxPosition.IsPositive() {
		return errors.New("cash and max position must be positive")
	}
	if c.MinOrder.IsNegative() || c.TakeProfit.IsNegative() || c.MaxEntriesPerDay < 0 {
		return errors.New("limits cannot be negative")
	}
	for name, rate := range map[string]decimal.Decimal{
		"fee": c.FeeRate, "slippage": c.SlippageRate, "stop loss": c.StopLoss,
		"trailing stop": c.TrailingStop, "max drawdown": c.MaxDrawdown,
	} {
		if rate.IsNegative() || rate.GreaterThanOrEqual(one) {
			return fmt.Errorf("%s must be a fraction from 0 up to 1, got %s", name, rate)
		}
	}
	return nil
}

type Order struct {
	Side   models.Side `json:"side"`
	Reason string      `json:"reason"`
}

type State struct {
	Cash         decimal.Decimal             `json:"cash"`
	Positions    map[string]*models.Position `json:"positions"`
	Pending      map[string]Order            `json:"pending"`
	Targets      map[string]bool             `json:"targets"`
	Prices       map[string]decimal.Decimal  `json:"prices"`
	Trades       []models.Trade              `json:"trades"`
	RealizedPnL  decimal.Decimal             `json:"realized_pnl"`
	Fees         decimal.Decimal             `json:"fees"`
	PeakEquity   decimal.Decimal             `json:"peak_equity"`
	Halted       bool                        `json:"halted"`
	EntryDay     string                      `json:"entry_day"`
	EntriesToday int                         `json:"entries_today"`
}

func NewState(cash decimal.Decimal) *State {
	return &State{
		Cash:       cash,
		PeakEquity: cash,
		Positions:  map[string]*models.Position{},
		Pending:    map[string]Order{},
		Targets:    map[string]bool{},
		Prices:     map[string]decimal.Decimal{},
	}
}

func (s *State) Equity() decimal.Decimal {
	total := s.Cash
	for symbol, p := range s.Positions {
		total = total.Add(p.Quantity.Mul(s.Prices[symbol]))
	}
	return total
}

type Engine struct {
	cfg   Config
	state *State
	log   *slog.Logger
}

func New(cfg Config, state *State, log *slog.Logger) (*Engine, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Engine{cfg: cfg, state: state, log: log}, nil
}

func (e *Engine) State() *State { return e.state }

func (e *Engine) SetTarget(symbol string, long bool) {
	if e.state.Targets[symbol] == long {
		return
	}
	e.state.Targets[symbol] = long
	side := models.Sell
	if long {
		side = models.Buy
	}
	e.state.Pending[symbol] = Order{Side: side, Reason: "signal"}
}

func (e *Engine) OnPrice(symbol string, price decimal.Decimal, at time.Time) {
	e.state.Prices[symbol] = price
	if order, ok := e.state.Pending[symbol]; ok {
		delete(e.state.Pending, symbol)
		if order.Side == models.Buy {
			e.Mark()
			e.buy(symbol, price, order.Reason, at)
		} else {
			e.sell(symbol, price, order.Reason, at)
		}
	}
	p := e.state.Positions[symbol]
	if p == nil {
		return
	}
	if level, reason := e.stopLevel(p); reason != "" && price.LessThanOrEqual(level) {
		e.sell(symbol, price, reason, at)
		return
	}
	if level, ok := e.profitLevel(p); ok && price.GreaterThanOrEqual(level) {
		e.sell(symbol, price, "take profit", at)
		return
	}
	p.Peak = decimal.Max(p.Peak, price)
}

func (e *Engine) OnRange(symbol string, high, low decimal.Decimal, at time.Time) {
	p := e.state.Positions[symbol]
	if p == nil {
		return
	}
	if level, reason := e.stopLevel(p); reason != "" && low.LessThanOrEqual(level) {
		e.sell(symbol, level, reason, at)
		return
	}
	if level, ok := e.profitLevel(p); ok && high.GreaterThanOrEqual(level) {
		e.sell(symbol, level, "take profit", at)
		return
	}
	p.Peak = decimal.Max(p.Peak, high)
}

func (e *Engine) SetClose(symbol string, price decimal.Decimal) {
	e.state.Prices[symbol] = price
}

func (e *Engine) Mark() decimal.Decimal {
	equity := e.state.Equity()
	e.state.PeakEquity = decimal.Max(e.state.PeakEquity, equity)
	if e.state.Halted || !e.cfg.MaxDrawdown.IsPositive() {
		return equity
	}
	floor := e.state.PeakEquity.Mul(one.Sub(e.cfg.MaxDrawdown))
	if equity.GreaterThan(floor) {
		return equity
	}
	e.state.Halted = true
	e.log.Warn("drawdown limit reached, closing everything", "equity", equity.StringFixed(2), "peak", e.state.PeakEquity.StringFixed(2))
	for _, symbol := range sortedKeys(e.state.Positions) {
		e.state.Pending[symbol] = Order{Side: models.Sell, Reason: "drawdown limit"}
	}
	return equity
}

func (e *Engine) stopLevel(p *models.Position) (level decimal.Decimal, reason string) {
	if e.cfg.StopLoss.IsPositive() {
		level, reason = p.Entry.Mul(one.Sub(e.cfg.StopLoss)), "stop loss"
	}
	if e.cfg.TrailingStop.IsPositive() {
		if trail := p.Peak.Mul(one.Sub(e.cfg.TrailingStop)); reason == "" || trail.GreaterThan(level) {
			level, reason = trail, "trailing stop"
		}
	}
	return level, reason
}

func (e *Engine) profitLevel(p *models.Position) (decimal.Decimal, bool) {
	return p.Entry.Mul(one.Add(e.cfg.TakeProfit)), e.cfg.TakeProfit.IsPositive()
}

func (e *Engine) buy(symbol string, price decimal.Decimal, reason string, at time.Time) {
	if e.state.Positions[symbol] != nil {
		return
	}
	day := at.UTC().Format(time.DateOnly)
	if e.state.EntryDay != day {
		e.state.EntryDay, e.state.EntriesToday = day, 0
	}
	fill := price.Mul(one.Add(e.cfg.SlippageRate))
	quantity := e.cfg.affordable(e.state.Cash, fill)
	value := quantity.Mul(fill)
	switch {
	case e.state.Halted:
		e.log.Info("buy refused", "symbol", symbol, "why", "drawdown limit was reached")
		return
	case e.cfg.MaxEntriesPerDay > 0 && e.state.EntriesToday >= e.cfg.MaxEntriesPerDay:
		e.log.Info("buy refused", "symbol", symbol, "why", "daily limit was reached")
		return
	case !quantity.IsPositive() || value.LessThan(e.cfg.MinOrder):
		e.log.Info("buy refused", "symbol", symbol, "why", "not enough cash")
		return
	}
	fee := value.Mul(e.cfg.FeeRate)
	cost := value.Add(fee)
	e.state.Cash = e.state.Cash.Sub(cost)
	e.state.EntriesToday++
	e.state.Positions[symbol] = &models.Position{Quantity: quantity, Entry: fill, Cost: cost, Peak: fill, OpenedAt: at}
	e.record(models.Trade{Symbol: symbol, Side: models.Buy, Quantity: quantity, Price: fill, Fee: fee, Reason: reason, Time: at})
}

func (e *Engine) sell(symbol string, price decimal.Decimal, reason string, at time.Time) {
	p := e.state.Positions[symbol]
	if p == nil {
		return
	}
	fill := price.Mul(one.Sub(e.cfg.SlippageRate))
	value := p.Quantity.Mul(fill)
	fee := value.Mul(e.cfg.FeeRate)
	pnl := value.Sub(fee).Sub(p.Cost)
	e.state.Cash = e.state.Cash.Add(value).Sub(fee)
	e.state.RealizedPnL = e.state.RealizedPnL.Add(pnl)
	delete(e.state.Positions, symbol)
	delete(e.state.Pending, symbol)
	e.record(models.Trade{Symbol: symbol, Side: models.Sell, Quantity: p.Quantity, Price: fill, Fee: fee, PnL: pnl, Reason: reason, Time: at})
}

func (e *Engine) record(t models.Trade) {
	e.state.Fees = e.state.Fees.Add(t.Fee)
	e.state.Trades = append(e.state.Trades, t)
	e.log.Info("trade", "symbol", t.Symbol, "side", t.Side, "quantity", t.Quantity, "price", t.Price.StringFixed(2),
		"reason", t.Reason, "pnl", t.PnL.StringFixed(2), "at", t.Time.Format(time.RFC3339))
}

func (c Config) affordable(cash, fill decimal.Decimal) decimal.Decimal {
	byCash := cash.Div(fill.Mul(one.Add(c.FeeRate)))
	return decimal.Min(byCash, c.MaxPosition.Div(fill)).Truncate(quantityPlaces)
}

type Hold struct {
	Cash       decimal.Decimal            `json:"cash"`
	Quantities map[string]decimal.Decimal `json:"quantities"`
}

func NewHold(cash decimal.Decimal) *Hold {
	return &Hold{Cash: cash, Quantities: map[string]decimal.Decimal{}}
}

func (h *Hold) Buy(cfg Config, symbol string, price decimal.Decimal) {
	if _, done := h.Quantities[symbol]; done {
		return
	}
	fill := price.Mul(one.Add(cfg.SlippageRate))
	quantity := decimal.Max(cfg.affordable(h.Cash, fill), decimal.Zero)
	if quantity.Mul(fill).LessThan(cfg.MinOrder) {
		quantity = decimal.Zero
	}
	h.Quantities[symbol] = quantity
	h.Cash = h.Cash.Sub(quantity.Mul(fill).Mul(one.Add(cfg.FeeRate)))
}

func (h *Hold) Equity(prices map[string]decimal.Decimal) decimal.Decimal {
	total := h.Cash
	for symbol, quantity := range h.Quantities {
		total = total.Add(quantity.Mul(prices[symbol]))
	}
	return total
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
