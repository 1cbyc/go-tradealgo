// Package paper trades live prices with pretend money.
package paper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/1cbyc/trade-algo-go/internal/strategies"
	"github.com/shopspring/decimal"
)

const (
	// settle is how long after the hour a bar is given to become final.
	settle = 15 * time.Second
	// maxQuoteAge is how old a price can be and still be traded on.
	maxQuoteAge = 2 * time.Minute
	// maxClockError is how far ahead of this computer's clock a price can be.
	maxClockError = time.Minute
	saveEvery     = time.Minute
	statusEvery   = time.Hour
)

// maxJump is the largest move between two readings that is believed at once.
// A larger one has to be confirmed by the next reading.
var maxJump = decimal.RequireFromString("0.1")

// Market is where prices come from.
type Market interface {
	Quote(ctx context.Context, product string) (models.Quote, error)
	Bars(ctx context.Context, product string, start, end time.Time) ([]models.Bar, error)
}

type Runner struct {
	path       string
	market     Market
	state      *State
	engine     *engine.Engine
	strategies map[string]strategies.Strategy
	doubted    map[string]decimal.Decimal
	now        func() time.Time
	log        *slog.Logger
}

// Open carries on with the run saved at path, or starts one.
func Open(ctx context.Context, path string, cfg Config, market Market, now func() time.Time, log *slog.Logger) (*Runner, error) {
	if len(cfg.Products) == 0 {
		return nil, errors.New("no products to trade")
	}
	r := &Runner{path: path, market: market, now: now, log: log,
		strategies: map[string]strategies.Strategy{}, doubted: map[string]decimal.Decimal{}}
	for _, product := range cfg.Products {
		if r.strategies[product] != nil {
			return nil, fmt.Errorf("%s is listed twice", product)
		}
		strategy, err := strategies.New(cfg.Strategy)
		if err != nil {
			return nil, err
		}
		r.strategies[product] = strategy
	}

	state, err := Load(path)
	fresh := errors.Is(err, ErrNoRun)
	if err != nil && !fresh {
		return nil, err
	}
	if fresh {
		// A day of slack covers hours in which nothing traded.
		warmup := time.Duration(r.strategies[cfg.Products[0]].Warmup()+24) * models.BarLength
		state = &State{
			Config: cfg, StartedAt: now().UTC(), UpdatedAt: now().UTC(),
			HistoryStart: r.closedHour().Add(-warmup),
			LastBar:      map[string]time.Time{},
			Engine:       engine.NewState(cfg.Engine.Cash),
			Hold:         engine.NewHold(cfg.Engine.Cash),
		}
	} else if !sameConfig(state.Config, cfg) {
		return nil, fmt.Errorf("the run saved at %s uses different settings, so use those or choose another -state file", path)
	}
	r.state = state
	if r.engine, err = engine.New(cfg.Engine, state.Engine, log); err != nil {
		return nil, err
	}

	// Strategies are not saved. They are rebuilt by replaying the same bars.
	for _, product := range cfg.Products {
		end := r.closedHour()
		if !fresh {
			end = state.LastBar[product].Add(models.BarLength)
		}
		bars, err := market.Bars(ctx, product, state.HistoryStart, end)
		if err != nil {
			return nil, fmt.Errorf("loading %s history: %w", product, err)
		}
		if need := r.strategies[product].Warmup(); len(bars) < need {
			return nil, fmt.Errorf("%s has %d hours of history, the strategy needs %d", product, len(bars), need)
		}
		long := false
		for _, bar := range bars {
			long = r.strategies[product].Update(bar.Close.InexactFloat64())
		}
		if fresh {
			state.LastBar[product] = bars[len(bars)-1].Start
			r.engine.SetTarget(product, long)
		}
	}
	return r, r.save()
}

func (r *Runner) State() *State { return r.state }

// Run trades until ctx ends. Losing the connection only pauses it.
func (r *Runner) Run(ctx context.Context, every time.Duration) error {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	saved, reported := r.now(), time.Time{}
	for {
		trades := len(r.state.Engine.Trades)
		if err := r.Step(ctx); err != nil && ctx.Err() == nil {
			r.log.Warn("could not update, will try again", "error", err)
		}
		now := r.now()
		if len(r.state.Engine.Trades) != trades || now.Sub(saved) >= saveEvery {
			if err := r.save(); err != nil {
				return fmt.Errorf("saving the run: %w", err)
			}
			saved = now
		}
		if len(r.state.Samples) > 0 && now.Sub(reported) >= statusEvery {
			r.log.Info("status", "equity", r.state.Engine.Equity().StringFixed(2),
				"buy_and_hold", r.state.Hold.Equity(r.state.Engine.Prices).StringFixed(2),
				"cash", r.state.Engine.Cash.StringFixed(2), "open", len(r.state.Engine.Positions), "trades", len(r.state.Engine.Trades))
			reported = now
		}
		select {
		case <-ctx.Done():
			return r.save()
		case <-ticker.C:
		}
	}
}

// Step reads the market once. A problem with one product does not stop the
// others, and whatever was missed is picked up by a later step.
func (r *Runner) Step(ctx context.Context) error {
	var problems []error
	for _, product := range r.state.Config.Products {
		if err := r.readBars(ctx, product); err != nil {
			problems = append(problems, err)
			continue
		}
		if err := r.readQuote(ctx, product); err != nil {
			problems = append(problems, err)
		}
	}
	if len(r.state.Hold.Quantities) < len(r.state.Config.Products) {
		return errors.Join(problems...) // not every product has a price yet
	}
	r.state.UpdatedAt = r.now().UTC()
	equity := r.engine.Mark()
	if n := len(r.state.Samples); n == 0 || r.closedHour().After(r.state.Samples[n-1].Time.Truncate(models.BarLength)) {
		r.state.Samples = append(r.state.Samples, models.Sample{
			Time: r.state.UpdatedAt, Equity: equity, Benchmark: r.state.Hold.Equity(r.state.Engine.Prices),
		})
	}
	return errors.Join(problems...)
}

// readBars gives finished bars to the strategy. After a long gap only the
// latest signal counts, and it fills at today's price.
func (r *Runner) readBars(ctx context.Context, product string) error {
	start, end := r.state.LastBar[product].Add(models.BarLength), r.closedHour()
	if !start.Before(end) {
		return nil
	}
	bars, err := r.market.Bars(ctx, product, start, end)
	if err != nil {
		return fmt.Errorf("%s bars: %w", product, err)
	}
	for _, bar := range bars {
		r.engine.SetTarget(product, r.strategies[product].Update(bar.Close.InexactFloat64()))
		r.state.LastBar[product] = bar.Start
	}
	return nil
}

func (r *Runner) readQuote(ctx context.Context, product string) error {
	quote, err := r.market.Quote(ctx, product)
	if err != nil {
		return fmt.Errorf("%s price: %w", product, err)
	}
	if age := r.now().Sub(quote.Time); age > maxQuoteAge {
		return fmt.Errorf("%s price is %s old, ignoring it", product, age.Round(time.Second))
	} else if age < -maxClockError {
		return fmt.Errorf("%s price is %s ahead of this computer's clock, ignoring it", product, -age.Round(time.Second))
	}
	if closed := r.state.LastBar[product].Add(models.BarLength); quote.Time.Before(closed) {
		return fmt.Errorf("%s has not traded since the latest bar closed, waiting", product)
	}
	if last, ok := r.state.Engine.Prices[product]; ok && jumped(last, quote.Price) {
		doubted, seen := r.doubted[product]
		if !seen || jumped(doubted, quote.Price) {
			r.doubted[product] = quote.Price
			return fmt.Errorf("%s moved from %s to %s at once, waiting for another reading", product, last, quote.Price)
		}
	}
	delete(r.doubted, product)
	r.state.Hold.Buy(r.state.Config.Engine, product, quote.Price)
	r.engine.OnPrice(product, quote.Price, quote.Time)
	return nil
}

func jumped(from, to decimal.Decimal) bool {
	return to.Sub(from).Abs().GreaterThan(from.Mul(maxJump))
}

// closedHour is the end of the latest bar that is final.
func (r *Runner) closedHour() time.Time {
	return r.now().UTC().Add(-settle).Truncate(models.BarLength)
}

func (r *Runner) save() error { return r.state.save(r.path) }
