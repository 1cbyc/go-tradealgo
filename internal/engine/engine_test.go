package engine

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/shopspring/decimal"
)

var (
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	noon  = time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func free() Config { return Config{Cash: d("1000"), MaxPosition: d("1000")} }

func start(t *testing.T, cfg Config) *Engine {
	t.Helper()
	e, err := New(cfg, NewState(cfg.Cash), quiet)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func want(t *testing.T, name string, got decimal.Decimal, expected string) {
	t.Helper()
	if !got.Equal(d(expected)) {
		t.Errorf("%s = %s, want %s", name, got, expected)
	}
}

// bought returns an engine holding 10 units bought at 100.
func bought(t *testing.T, cfg Config) *Engine {
	t.Helper()
	e := start(t, cfg)
	e.SetTarget("X", true)
	e.OnPrice("X", d("100"), noon)
	if e.State().Positions["X"] == nil {
		t.Fatal("the buy did not fill")
	}
	return e
}

func lastTrade(t *testing.T, e *Engine) models.Trade {
	t.Helper()
	trades := e.State().Trades
	if len(trades) == 0 {
		t.Fatal("no trades")
	}
	return trades[len(trades)-1]
}

func TestOrderFillsAtTheNextPrice(t *testing.T) {
	e := start(t, free())
	e.OnPrice("X", d("90"), noon)
	e.SetTarget("X", true)
	if len(e.State().Trades) != 0 {
		t.Fatal("filled at the price that made the signal")
	}
	e.OnPrice("X", d("100"), noon)
	want(t, "fill", lastTrade(t, e).Price, "100")
}

func TestCostsAndProfitReconcile(t *testing.T) {
	cfg := free()
	cfg.MaxPosition, cfg.FeeRate, cfg.SlippageRate = d("505"), d("0.01"), d("0.01")
	e := bought(t, cfg)
	want(t, "cash after buy", e.State().Cash, "489.95") // 5 at 101, plus a 5.05 fee
	e.SetTarget("X", false)
	e.OnPrice("X", d("200"), noon)
	sell := lastTrade(t, e)
	want(t, "sell price", sell.Price, "198")
	want(t, "profit", sell.PnL, "470.05") // 990 - 9.90 - 510.05
	want(t, "cash", e.State().Cash, "1470.05")
	want(t, "cash less start", e.State().Cash.Sub(cfg.Cash), e.State().RealizedPnL.String())
	want(t, "fees", e.State().Fees, "14.95")
}

func TestBuyNeverOverspends(t *testing.T) {
	cfg := free()
	cfg.FeeRate, cfg.SlippageRate = d("0.001"), d("0.0005")
	e := start(t, cfg)
	e.SetTarget("X", true)
	e.OnPrice("X", d("0.37"), noon)
	if cash := e.State().Cash; cash.IsNegative() || cash.GreaterThan(d("0.01")) {
		t.Errorf("cash = %s, want almost nothing and never below zero", cash)
	}
}

func TestLimitsCloseThePosition(t *testing.T) {
	tests := []struct {
		name   string
		set    func(*Config)
		prices []string
		reason string
	}{
		{"stop loss", func(c *Config) { c.StopLoss = d("0.05") }, []string{"96", "95"}, "stop loss"},
		{"take profit", func(c *Config) { c.TakeProfit = d("0.1") }, []string{"109", "110"}, "take profit"},
		{"trailing stop", func(c *Config) { c.TrailingStop = d("0.1") }, []string{"200", "181", "180"}, "trailing stop"},
		{"higher stop wins", func(c *Config) { c.StopLoss, c.TrailingStop = d("0.05"), d("0.1") }, []string{"95"}, "stop loss"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := free()
			tt.set(&cfg)
			e := bought(t, cfg)
			for i, price := range tt.prices {
				if len(e.State().Trades) != 1 {
					t.Fatalf("sold before price %d", i)
				}
				e.OnPrice("X", d(price), noon)
			}
			sell := lastTrade(t, e)
			if sell.Side != models.Sell || sell.Reason != tt.reason {
				t.Errorf("last trade is %s for %q, want a sell for %q", sell.Side, sell.Reason, tt.reason)
			}
		})
	}
}

func TestStopInsideABarFillsAtTheStopAndComesBeforeProfit(t *testing.T) {
	cfg := free()
	cfg.StopLoss, cfg.TakeProfit = d("0.05"), d("0.1")
	e := bought(t, cfg)
	e.OnRange("X", d("120"), d("80"), noon)
	sell := lastTrade(t, e)
	want(t, "price", sell.Price, "95")
	if sell.Reason != "stop loss" {
		t.Errorf("reason = %q", sell.Reason)
	}
}

func TestPriceGapFillsAtTheWorsePrice(t *testing.T) {
	cfg := free()
	cfg.StopLoss = d("0.05")
	e := bought(t, cfg)
	e.OnPrice("X", d("70"), noon)
	want(t, "price", lastTrade(t, e).Price, "70")
}

func TestNoRebuyAfterAStopUntilANewSignal(t *testing.T) {
	cfg := free()
	cfg.StopLoss = d("0.05")
	e := bought(t, cfg)
	e.OnPrice("X", d("90"), noon)
	e.SetTarget("X", true)
	e.OnPrice("X", d("100"), noon)
	if len(e.State().Trades) != 2 {
		t.Fatal("bought again on the old signal")
	}
	e.SetTarget("X", false)
	e.SetTarget("X", true)
	e.OnPrice("X", d("100"), noon)
	if len(e.State().Trades) != 3 {
		t.Fatal("ignored the new signal")
	}
}

func TestAPositionThatOutgrewTheLimitCanBeSold(t *testing.T) {
	e := bought(t, free())
	e.SetTarget("X", false)
	e.OnPrice("X", d("5000"), noon)
	want(t, "cash", e.State().Cash, "50000")
}

func TestDrawdownLimitSellsAndStopsBuying(t *testing.T) {
	cfg := free()
	cfg.MaxDrawdown = d("0.2")
	e := bought(t, cfg)
	e.OnPrice("X", d("81"), noon)
	e.Mark()
	if e.State().Halted {
		t.Fatal("halted too early")
	}
	e.OnPrice("X", d("80"), noon)
	e.Mark()
	e.OnPrice("X", d("79"), noon)
	if sell := lastTrade(t, e); sell.Reason != "drawdown limit" || !sell.Price.Equal(d("79")) {
		t.Fatalf("last trade = %+v", sell)
	}
	e.SetTarget("X", false)
	e.SetTarget("X", true)
	e.OnPrice("X", d("100"), noon)
	if len(e.State().Positions) != 0 {
		t.Fatal("bought after halting")
	}
}

func TestDailyEntryLimitResetsAtMidnight(t *testing.T) {
	cfg := free()
	cfg.MaxEntriesPerDay = 1
	e := bought(t, cfg)
	again := func(at time.Time) {
		e.SetTarget("X", false)
		e.OnPrice("X", d("100"), at)
		e.SetTarget("X", true)
		e.OnPrice("X", d("100"), at)
	}
	again(noon.Add(time.Hour))
	if e.State().Positions["X"] != nil {
		t.Fatal("bought twice in a day")
	}
	again(noon.Add(24 * time.Hour))
	if e.State().Positions["X"] == nil {
		t.Fatal("did not buy the next day")
	}
}

func TestHoldSharesCashBetweenSymbols(t *testing.T) {
	cfg := free()
	cfg.MaxPosition = d("600")
	h := NewHold(cfg.Cash)
	h.Buy(cfg, "A", d("100"))
	h.Buy(cfg, "A", d("1"))
	h.Buy(cfg, "B", d("100"))
	want(t, "A", h.Quantities["A"], "6")
	want(t, "B", h.Quantities["B"], "4")
	want(t, "equity", h.Equity(map[string]decimal.Decimal{"A": d("200"), "B": d("50")}), "1400")
}

func TestAFallInOneSymbolBlocksABuyInAnother(t *testing.T) {
	cfg := free()
	cfg.MaxPosition, cfg.MaxDrawdown = d("500"), d("0.2")
	e := bought(t, cfg)
	e.SetTarget("Y", true)
	e.OnPrice("X", d("50"), noon) // the account is now down 25%
	e.OnPrice("Y", d("10"), noon)
	if e.State().Positions["Y"] != nil {
		t.Error("bought after the drawdown limit was passed")
	}
}

func TestHoldFollowsTheSmallestOrder(t *testing.T) {
	cfg := free()
	cfg.MinOrder, cfg.MaxPosition = d("50"), d("40")
	h := NewHold(cfg.Cash)
	h.Buy(cfg, "A", d("1"))
	want(t, "cash", h.Cash, "1000")
}

func TestBadConfigIsRejected(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"no cash":       func(c *Config) { c.Cash = d("0") },
		"no size":       func(c *Config) { c.MaxPosition = d("0") },
		"negative fee":  func(c *Config) { c.FeeRate = d("-0.1") },
		"percent typed": func(c *Config) { c.StopLoss = d("5") },
	} {
		cfg := free()
		change(&cfg)
		if cfg.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
