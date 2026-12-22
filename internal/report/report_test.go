package report

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/shopspring/decimal"
)

func samples(values ...int64) (out []models.Sample) {
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, v := range values {
		out = append(out, models.Sample{Time: start.Add(time.Duration(i) * time.Hour), Equity: decimal.NewFromInt(v), Benchmark: decimal.NewFromInt(100)})
	}
	return out
}

func TestReturnAndDrawdownStartFromTheCash(t *testing.T) {
	cash := decimal.NewFromInt(100)
	r := New(cash, engine.NewState(cash), samples(90, 120, 60))
	if math.Abs(r.Return+0.4) > 1e-9 || math.Abs(r.MaxDrawdown+0.5) > 1e-9 || r.Benchmark != 0 {
		t.Errorf("got %+v", r)
	}
	if first := New(cash, engine.NewState(cash), samples(90)); math.Abs(first.MaxDrawdown+0.1) > 1e-9 {
		t.Errorf("an immediate loss gives drawdown %f, want -0.1", first.MaxDrawdown)
	}
}

func TestSharpeMatchesAHandCalculation(t *testing.T) {
	// Returns are 0 and 10%: mean 0.05, sample deviation 0.0707.
	if got, want := sharpe([]float64{100, 100, 110}), math.Sqrt(0.5)*math.Sqrt(8760); math.Abs(got-want) > 1e-6 {
		t.Errorf("got %f, want %f", got, want)
	}
}

func TestAHaltIsShown(t *testing.T) {
	cash := decimal.NewFromInt(100)
	state := engine.NewState(cash)
	state.Halted = true
	var out strings.Builder
	if err := New(cash, state, samples(100)).Write(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "halted") || !strings.Contains(out.String(), "n/a") {
		t.Errorf("got:\n%s", &out)
	}
}
