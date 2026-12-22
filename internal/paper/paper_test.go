package paper

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/backtest"
	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/1cbyc/trade-algo-go/internal/simulator"
	"github.com/1cbyc/trade-algo-go/internal/strategies"
	"github.com/shopspring/decimal"
)

var (
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	day   = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
)

// replay is a market that plays back bars as its clock moves. The price at any
// moment is the opening price of the current hour, as in a backtest.
type replay struct {
	bars  []models.Bar
	clock time.Time
	down  bool
	age   time.Duration
	price *decimal.Decimal
}

func (m *replay) now() time.Time { return m.clock }

func (m *replay) Quote(context.Context, string) (models.Quote, error) {
	if m.down {
		return models.Quote{}, errors.New("no connection")
	}
	price := m.bars[int(m.clock.Sub(m.bars[0].Start)/time.Hour)].Open
	if m.price != nil {
		price = *m.price
	}
	return models.Quote{Price: price, Time: m.clock.Add(-m.age)}, nil
}

func (m *replay) Bars(_ context.Context, _ string, start, end time.Time) ([]models.Bar, error) {
	if m.down {
		return nil, errors.New("no connection")
	}
	var out []models.Bar
	for _, b := range m.bars {
		if !b.Start.Before(start) && b.Start.Before(end) {
			if b.End().After(m.clock) {
				return nil, errors.New("asked for an unfinished bar")
			}
			out = append(out, b)
		}
	}
	return out, nil
}

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func testConfig() Config {
	return Config{
		Products: []string{"X"},
		Strategy: strategies.Settings{Name: "sma", Short: 5, Long: 20},
		Engine:   engine.Config{Cash: d("10000"), MaxPosition: d("5000"), MinOrder: d("10"), FeeRate: d("0.001"), SlippageRate: d("0.0005")},
	}
}

const warm = 44 // the long window plus a day of slack

func newReplay(count int) *replay {
	return &replay{bars: simulator.Bars(day, count, 100, 0.01, 11), clock: day.Add(warm*time.Hour + 20*time.Second)}
}

func open(t *testing.T, path string, m *replay, cfg Config) *Runner {
	t.Helper()
	r, err := Open(context.Background(), path, cfg, m, m.now, quiet)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func step(t *testing.T, r *Runner) {
	t.Helper()
	if err := r.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func summary(trades []models.Trade) (out []string) {
	for _, trade := range trades {
		out = append(out, string(trade.Side)+" "+trade.Quantity.String()+" at "+trade.Price.String())
	}
	return out
}

func TestLiveTradingMatchesTheBacktestEvenWithRestarts(t *testing.T) {
	m, cfg := newReplay(600), testConfig()
	path := filepath.Join(t.TempDir(), "run.json")
	r := open(t, path, m, cfg)
	for hour := warm; hour < 600; hour++ {
		m.clock = day.Add(time.Duration(hour)*time.Hour + 20*time.Second)
		step(t, r)
		if hour%50 == 0 {
			if err := r.save(); err != nil {
				t.Fatal(err)
			}
			r = open(t, path, m, cfg)
		}
	}

	strategy, err := strategies.New(cfg.Strategy)
	if err != nil {
		t.Fatal(err)
	}
	past, err := backtest.Run(cfg.Engine, "X", strategy, m.bars[:warm], m.bars[warm:], quiet)
	if err != nil {
		t.Fatal(err)
	}
	live, tested := summary(r.state.Engine.Trades), summary(past.State.Trades)
	if len(live) < 10 {
		t.Fatalf("only %d trades, too few to prove anything", len(live))
	}
	if !reflect.DeepEqual(live, tested) {
		t.Errorf("live   %v\ntested %v", live, tested)
	}
	if len(r.state.Samples) != 600-warm {
		t.Errorf("%d hourly samples, want %d", len(r.state.Samples), 600-warm)
	}
}

func TestLostConnectionCatchesUp(t *testing.T) {
	m := newReplay(200)
	r := open(t, filepath.Join(t.TempDir(), "run.json"), m, testConfig())
	step(t, r)
	m.down = true
	m.clock = m.clock.Add(10 * time.Hour)
	if r.Step(context.Background()) == nil {
		t.Fatal("a lost connection was not reported")
	}
	m.down = false
	step(t, r)
	if want := day.Add((warm + 9) * time.Hour); !r.state.LastBar["X"].Equal(want) {
		t.Errorf("last bar is %s, want %s", r.state.LastBar["X"], want)
	}
}

func TestOldAndImpossiblePricesAreIgnored(t *testing.T) {
	m := newReplay(200)
	r := open(t, filepath.Join(t.TempDir(), "run.json"), m, testConfig())
	step(t, r)
	before := r.state.Engine.Prices["X"]

	m.age = 5 * time.Minute
	if r.Step(context.Background()) == nil {
		t.Error("an old price was not reported")
	}
	if !r.state.Engine.Prices["X"].Equal(before) {
		t.Error("an old price was used")
	}
	m.age = -5 * time.Minute
	if r.Step(context.Background()) == nil {
		t.Error("a price from the future was used")
	}
	m.age = 0

	jump := before.Mul(d("3"))
	m.price = &jump
	if r.Step(context.Background()) == nil || !r.state.Engine.Prices["X"].Equal(before) {
		t.Error("one wild reading was believed")
	}
	step(t, r)
	if !r.state.Engine.Prices["X"].Equal(jump) {
		t.Error("a confirmed move was ignored")
	}
}

func TestARunCannotChangeSettings(t *testing.T) {
	m := newReplay(200)
	path := filepath.Join(t.TempDir(), "run.json")
	open(t, path, m, testConfig())
	cfg := testConfig()
	cfg.Engine.FeeRate = d("0")
	if _, err := Open(context.Background(), path, cfg, m, m.now, quiet); err == nil {
		t.Error("settings were changed half way through")
	}
}

func TestShortHistoryIsRefused(t *testing.T) {
	m := newReplay(200)
	m.clock = day.Add(10 * time.Hour)
	if _, err := Open(context.Background(), filepath.Join(t.TempDir(), "run.json"), testConfig(), m, m.now, quiet); err == nil {
		t.Error("started without enough history")
	}
}

func TestOnlyOneProgramCanTradeARun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.json")
	release, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path); err == nil {
		t.Fatal("two programs could trade the same run")
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	again, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = again()
}

func TestASignalNeverFillsAtAnOlderPrice(t *testing.T) {
	m := newReplay(200)
	r := open(t, filepath.Join(t.TempDir(), "run.json"), m, testConfig())
	step(t, r)
	before := r.state.Engine.Prices["X"]
	m.clock = m.clock.Add(time.Hour)
	m.age = 40 * time.Second // the clock is 20 seconds past the hour
	if r.Step(context.Background()) == nil || !r.state.Engine.Prices["X"].Equal(before) {
		t.Error("a price from before the latest bar closed was used")
	}
}

func TestDamagedRunsAreRefused(t *testing.T) {
	for _, text := range []string{"{", "{}", `{"engine":{},"hold":{},"last_bar":{}}`} {
		path := filepath.Join(t.TempDir(), "run.json")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || errors.Is(err, ErrNoRun) {
			t.Errorf("%s: got %v", text, err)
		}
	}
}

func TestReportDoesNotCountTheLatestSampleTwice(t *testing.T) {
	m := newReplay(200)
	r := open(t, filepath.Join(t.TempDir(), "run.json"), m, testConfig())
	step(t, r)
	if got := len(r.state.allSamples()); got != 1 {
		t.Errorf("%d samples, want 1", got)
	}
	m.clock = m.clock.Add(time.Minute)
	step(t, r)
	if got := len(r.state.allSamples()); got != 2 {
		t.Errorf("%d samples, want 2", got)
	}
}
