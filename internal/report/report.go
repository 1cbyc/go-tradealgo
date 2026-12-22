// Package report measures a run. Every figure comes from its trades and its
// account values.
package report

import (
	"fmt"
	"io"
	"math"
	"text/tabwriter"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/shopspring/decimal"
)

const year = 365 * 24 * time.Hour

type Report struct {
	Start, End    time.Time
	StartingCash  decimal.Decimal
	Equity        decimal.Decimal
	Cash          decimal.Decimal
	Realized      decimal.Decimal
	Unrealized    decimal.Decimal
	Fees          decimal.Decimal
	Return        float64
	Benchmark     float64
	MaxDrawdown   float64
	HoldDrawdown  float64
	Sharpe        float64 // NaN when there is too little to measure
	Trades        int
	Closed, Wins  int
	Halted        bool
	OpenPositions int
}

// New needs at least one sample. The samples are the hourly account values.
func New(cash decimal.Decimal, state *engine.State, samples []models.Sample) Report {
	last := samples[len(samples)-1]
	r := Report{
		Start: samples[0].Time, End: last.Time,
		StartingCash: cash, Equity: last.Equity, Cash: state.Cash,
		Realized: state.RealizedPnL, Fees: state.Fees,
		Return:        change(cash, last.Equity),
		Benchmark:     change(cash, last.Benchmark),
		Trades:        len(state.Trades),
		Halted:        state.Halted,
		OpenPositions: len(state.Positions),
	}
	for symbol, p := range state.Positions {
		r.Unrealized = r.Unrealized.Add(p.Quantity.Mul(state.Prices[symbol]).Sub(p.Cost))
	}
	for _, t := range state.Trades {
		if t.Side == models.Sell {
			r.Closed++
			if t.PnL.IsPositive() {
				r.Wins++
			}
		}
	}
	equity, hold := make([]float64, len(samples)), make([]float64, len(samples))
	for i, s := range samples {
		equity[i], hold[i] = s.Equity.InexactFloat64(), s.Benchmark.InexactFloat64()
	}
	begin := cash.InexactFloat64()
	r.MaxDrawdown, r.HoldDrawdown, r.Sharpe = drawdown(begin, equity), drawdown(begin, hold), sharpe(samples)
	return r
}

func change(from, to decimal.Decimal) float64 {
	return to.Div(from).InexactFloat64() - 1
}

// drawdown is the largest fall from a peak, counting the starting cash as one.
func drawdown(begin float64, values []float64) float64 {
	peak, worst := begin, 0.0
	for _, v := range values {
		peak = math.Max(peak, v)
		worst = math.Min(worst, v/peak-1)
	}
	return worst
}

// sharpe is the yearly return per unit of risk, with no risk-free rate taken off.
// Each return counts for the time it covers, so gaps do not distort it.
func sharpe(samples []models.Sample) float64 {
	type move struct{ change, years float64 }
	var moves []move
	total, years := 0.0, 0.0
	for i := 1; i < len(samples); i++ {
		before, after := samples[i-1], samples[i]
		m := move{change(before.Equity, after.Equity), float64(after.Time.Sub(before.Time)) / float64(year)}
		if m.years <= 0 {
			continue
		}
		moves = append(moves, m)
		total += m.change
		years += m.years
	}
	if len(moves) < 2 {
		return math.NaN()
	}
	yearly, variance := total/years, 0.0
	for _, m := range moves {
		surprise := m.change - yearly*m.years
		variance += surprise * surprise / m.years
	}
	deviation := math.Sqrt(variance / float64(len(moves)-1))
	if !(deviation > 0) {
		return math.NaN()
	}
	return yearly / deviation
}

func (r Report) Write(w io.Writer) error {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(name, format string, args ...any) { fmt.Fprintf(t, "  "+name+"\t"+format+"\n", args...) }
	row("period", "%s to %s", r.Start.Format("2006-01-02 15:04"), r.End.Format("2006-01-02 15:04 MST"))
	row("account", "$%s, from $%s", r.Equity.StringFixed(2), r.StartingCash.StringFixed(2))
	row("return", "%.2f%%", r.Return*100)
	row("buy and hold", "%.2f%%", r.Benchmark*100)
	row("max drawdown", "%.2f%% (buy and hold %.2f%%)", r.MaxDrawdown*100, r.HoldDrawdown*100)
	row("sharpe", "%s", number(r.Sharpe))
	row("trades", "%d, %d of %d closed at a profit", r.Trades, r.Wins, r.Closed)
	row("closed profit", "$%s", r.Realized.StringFixed(2))
	row("open profit", "$%s in %d open", r.Unrealized.StringFixed(2), r.OpenPositions)
	row("fees paid", "$%s", r.Fees.StringFixed(2))
	if r.Halted {
		row("halted", "the drawdown limit was reached, so buying stopped")
	}
	return t.Flush()
}

func number(v float64) string {
	if math.IsNaN(v) {
		return "n/a"
	}
	return fmt.Sprintf("%.2f", v)
}
