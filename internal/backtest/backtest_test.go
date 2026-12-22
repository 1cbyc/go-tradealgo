package backtest

import (
	"io"
	"log/slog"
	"math"
	"testing"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/1cbyc/trade-algo-go/internal/simulator"
	"github.com/1cbyc/trade-algo-go/internal/strategies"
	"github.com/shopspring/decimal"
)

var (
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	day   = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	fast  = strategies.Settings{Name: "sma", Short: 1, Long: 2}
)

func flat(prices ...float64) []models.Bar {
	var bars []models.Bar
	for i, p := range prices {
		v := decimal.NewFromFloat(p)
		bars = append(bars, models.Bar{Start: day.Add(time.Duration(i) * time.Hour), Open: v, High: v, Low: v, Close: v})
	}
	return bars
}

func run(t *testing.T, cfg engine.Config, s strategies.Settings, history, bars []models.Bar) Result {
	t.Helper()
	strategy, err := strategies.New(s)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Run(cfg, "X", strategy, history, bars, quiet)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func config(cash int64) engine.Config {
	return engine.Config{Cash: decimal.NewFromInt(cash), MaxPosition: decimal.NewFromInt(cash)}
}

func TestARiseThenAFallBuysThenSells(t *testing.T) {
	r := run(t, config(1000), fast, nil, flat(100, 110, 125, 150, 140, 120))
	if len(r.State.Trades) != 2 {
		t.Fatalf("got %d trades, want a buy and a sell", len(r.State.Trades))
	}
	// The rise shows at 110 and fills at 125. The fall shows at 140 and fills at 120.
	if buy, sell := r.State.Trades[0], r.State.Trades[1]; buy.Price.String() != "125" || sell.Price.String() != "120" {
		t.Errorf("filled at %s and %s, want 125 and 120", buy.Price, sell.Price)
	}
	if math.Abs(r.Report.Return+0.04) > 1e-9 || math.Abs(r.Report.Benchmark-0.2) > 1e-9 {
		t.Errorf("return %f, buy and hold %f, want -0.04 and 0.2", r.Report.Return, r.Report.Benchmark)
	}
	if math.Abs(r.Report.MaxDrawdown+0.2) > 1e-9 {
		t.Errorf("drawdown %f, want -0.2", r.Report.MaxDrawdown)
	}
}

func TestNoTradesMeansNoReturnWhateverTheCash(t *testing.T) {
	r := run(t, config(500_000), fast, nil, flat(100, 90, 80))
	if r.Report.Trades != 0 || r.Report.Return != 0 || !math.IsNaN(r.Report.Sharpe) {
		t.Errorf("got %+v", r.Report)
	}
}

func TestHistoryPreparesButNeverTrades(t *testing.T) {
	bars := flat(100, 110, 120, 130)
	r := run(t, config(1000), fast, bars[:3], bars[3:])
	if len(r.State.Trades) != 1 || !r.State.Trades[0].Time.Equal(bars[3].Start) {
		t.Errorf("trades = %+v, want one buy on the first tested bar", r.State.Trades)
	}
}

func TestLaterPricesDoNotChangeEarlierResults(t *testing.T) {
	bars := simulator.Bars(day, 2000, 100, 0.01, 3)
	s := strategies.Settings{Name: "ema", Short: 5, Long: 20}
	full, part := run(t, config(1000), s, nil, bars), run(t, config(1000), s, nil, bars[:1000])
	for i, sample := range part.Samples {
		if !sample.Equity.Equal(full.Samples[i].Equity) {
			t.Fatalf("account value differs at bar %d", i)
		}
	}
}

func TestAccountReconcilesWithTheTradeLog(t *testing.T) {
	cfg := config(10_000)
	cfg.FeeRate, cfg.SlippageRate = decimal.RequireFromString("0.001"), decimal.RequireFromString("0.0005")
	cfg.StopLoss, cfg.TrailingStop = decimal.RequireFromString("0.02"), decimal.RequireFromString("0.03")
	r := run(t, cfg, strategies.Settings{Name: "sma", Short: 5, Long: 20}, nil, simulator.Bars(day, 3000, 100, 0.01, 5))
	cash, pnl := cfg.Cash, decimal.Zero
	for _, trade := range r.State.Trades {
		value := trade.Price.Mul(trade.Quantity)
		if trade.Side == models.Buy {
			value = value.Neg()
		}
		cash = cash.Add(value).Sub(trade.Fee)
		pnl = pnl.Add(trade.PnL)
	}
	if len(r.State.Trades) < 20 {
		t.Fatalf("only %d trades, too few to prove anything", len(r.State.Trades))
	}
	if !cash.Equal(r.State.Cash) || !pnl.Equal(r.State.RealizedPnL) {
		t.Errorf("trades give cash %s and profit %s, account says %s and %s", cash, pnl, r.State.Cash, r.State.RealizedPnL)
	}
	if got := cfg.Cash.Add(r.Report.Realized).Add(r.Report.Unrealized); !got.Equal(r.Report.Equity) {
		t.Errorf("cash plus profits is %s, account is %s", got, r.Report.Equity)
	}
}

func TestBadBarsAreRejected(t *testing.T) {
	broken := flat(100, 100)
	broken[1].High = decimal.NewFromInt(50)
	repeated := flat(100, 100)
	repeated[1].Start = repeated[0].Start
	for name, bars := range map[string][]models.Bar{"none": nil, "zero price": flat(0), "outside range": broken, "repeated": repeated} {
		strategy, _ := strategies.New(fast)
		if _, err := Run(config(1000), "X", strategy, nil, bars, quiet); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDifferentPricesGiveDifferentResults(t *testing.T) {
	cfg := config(10_000)
	cfg.FeeRate = decimal.RequireFromString("0.001")
	seen := map[string]map[float64]bool{}
	const seeds = 3
	for seed := int64(1); seed <= seeds; seed++ {
		r := run(t, cfg, strategies.Settings{Name: "sma", Short: 5, Long: 20}, nil, simulator.Bars(day, 1000, 100, 0.01, seed)).Report
		for name, value := range map[string]float64{
			"return": r.Return, "buy and hold": r.Benchmark, "drawdown": r.MaxDrawdown, "sharpe": r.Sharpe,
			"fees": r.Fees.InexactFloat64(), "closed profit": r.Realized.InexactFloat64(),
		} {
			if math.IsNaN(value) {
				t.Errorf("%s could not be measured", name)
			}
			if seen[name] == nil {
				seen[name] = map[float64]bool{}
			}
			seen[name][value] = true
		}
	}
	for name, values := range seen {
		if len(values) != seeds {
			t.Errorf("%s was the same for different prices", name)
		}
	}
}
