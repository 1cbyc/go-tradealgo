// Command trade-algo-go tests trading strategies on past prices and paper
// trades them on live ones. It cannot place real orders.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/backtest"
	"github.com/1cbyc/trade-algo-go/internal/coinbase"
	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/1cbyc/trade-algo-go/internal/paper"
	"github.com/1cbyc/trade-algo-go/internal/simulator"
	"github.com/1cbyc/trade-algo-go/internal/strategies"
	"github.com/shopspring/decimal"
)

const usage = `usage: trade-algo-go <command> [flags]

  backtest  test a strategy on past Coinbase prices
  paper     trade live Coinbase prices with pretend money, until stopped
  status    show how the paper trading run is doing
  simulate  test a strategy on made-up prices, without a network

Add -h after a command to see its flags.
`

// maxMissing is the largest share of hours a backtest may lack.
const maxMissing = 0.01

// maxDays is far longer than any price history.
const maxDays = 20_000

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(errOut, usage)
		return errors.New("no command given")
	}
	switch args[0] {
	case "backtest":
		return runBacktest(ctx, args[1:], out, errOut)
	case "paper":
		return runPaper(ctx, args[1:], out, errOut)
	case "status":
		return runStatus(args[1:], out, errOut)
	case "simulate":
		return runSimulate(args[1:], out, errOut)
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return nil
	}
	fmt.Fprint(errOut, usage)
	return fmt.Errorf("unknown command %q", args[0])
}

// options are the flags shared by every command that trades.
type options struct {
	strategy strategies.Settings
	engine   engine.Config
	verbose  bool
}

func addOptions(f *flag.FlagSet) *options {
	o := &options{}
	f.StringVar(&o.strategy.Name, "strategy", "sma", "sma, ema or reversion")
	f.IntVar(&o.strategy.Short, "short", 72, "short window in hours (sma and ema)")
	f.IntVar(&o.strategy.Long, "long", 480, "long window in hours")
	f.Float64Var(&o.strategy.Entry, "entry", 2, "how many deviations below average to buy at (reversion)")
	money := func(to *decimal.Decimal, name, value, help string) {
		*to = decimal.RequireFromString(value)
		f.TextVar(to, name, *to, help)
	}
	money(&o.engine.Cash, "cash", "10000", "starting cash in dollars")
	money(&o.engine.MaxPosition, "max-position", "5000", "most to spend on one position, in dollars")
	money(&o.engine.MinOrder, "min-order", "10", "smallest buy, in dollars")
	money(&o.engine.FeeRate, "fee", "0.001", "fee on every fill, 0.001 is 0.1%")
	money(&o.engine.SlippageRate, "slippage", "0.0005", "how much worse than the quoted price each fill is")
	money(&o.engine.StopLoss, "stop-loss", "0", "sell this far below the buy price, 0.05 is 5% (0 is off)")
	money(&o.engine.TakeProfit, "take-profit", "0", "sell this far above the buy price (0 is off)")
	money(&o.engine.TrailingStop, "trailing-stop", "0", "sell this far below the highest price since the buy (0 is off)")
	money(&o.engine.MaxDrawdown, "max-drawdown", "0.25", "sell everything and stop once the account falls this far from its peak (0 is off)")
	f.IntVar(&o.engine.MaxEntriesPerDay, "max-entries", 10, "most buys in one UTC day (0 is no limit)")
	return o
}

func (o *options) check() error {
	if o.strategy.Name == "reversion" {
		o.strategy.Short = 0
	} else {
		o.strategy.Entry = 0
	}
	if _, err := strategies.New(o.strategy); err != nil {
		return err
	}
	return o.engine.Validate()
}

func parse(f *flag.FlagSet, args []string, errOut io.Writer) error {
	f.SetOutput(errOut)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", f.Arg(0))
	}
	return nil
}

func runBacktest(ctx context.Context, args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("backtest", flag.ContinueOnError)
	o := addOptions(f)
	product := f.String("product", "BTC-USD", "what to trade")
	days := f.Int("days", 365, "how many days to test")
	until := f.String("until", "", "last day to test, such as 2025-12-31 (default now)")
	data := f.String("data", "data", "folder for downloaded prices")
	f.BoolVar(&o.verbose, "v", false, "print every trade")
	if err := parse(f, args, errOut); err != nil {
		return err
	}
	if err := o.check(); err != nil {
		return err
	}
	if *days < 1 || *days > maxDays {
		return fmt.Errorf("-days must be from 1 to %d", maxDays)
	}
	end := time.Now().UTC().Add(-time.Minute).Truncate(models.BarLength)
	if *until != "" {
		day, err := time.Parse(time.DateOnly, *until)
		if err != nil {
			return fmt.Errorf("-until: %w", err)
		}
		if next := day.AddDate(0, 0, 1); next.Before(end) {
			end = next
		}
	}
	strategy, err := strategies.New(o.strategy)
	if err != nil {
		return err
	}
	start := end.AddDate(0, 0, -*days)
	first := start.Add(-time.Duration(strategy.Warmup()+24) * models.BarLength) // a day of slack for hours without trades
	market := coinbase.NewMarket(coinbase.NewClient(), filepath.Join(*data, "prices"))
	all, err := market.Bars(ctx, *product, first, end)
	if err != nil {
		return err
	}
	split := 0
	for split < len(all) && all[split].Start.Before(start) {
		split++
	}
	history, bars := all[:split], all[split:]
	if len(history) < strategy.Warmup() {
		return fmt.Errorf("%s has %d hours of prices before the test, the strategy needs %d", *product, len(history), strategy.Warmup())
	}
	expected := int(end.Sub(start) / models.BarLength)
	missing := expected - len(bars)
	if float64(missing) > float64(expected)*maxMissing {
		return fmt.Errorf("prices are missing for %d of %d hours", missing, expected)
	}
	fmt.Fprintf(out, "%s on %s, %d real hourly prices, %d hours missing\n", o.strategy, *product, len(bars), missing)
	return printBacktest(o, *product, strategy, history, bars, out, errOut)
}

func runSimulate(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("simulate", flag.ContinueOnError)
	o := addOptions(f)
	days := f.Int("days", 365, "how many days to make up")
	seed := f.Int64("seed", 1, "the same seed gives the same prices")
	volatility := f.Float64("volatility", 0.006, "typical move per hour, 0.006 is 0.6%")
	f.BoolVar(&o.verbose, "v", false, "print every trade")
	if err := parse(f, args, errOut); err != nil {
		return err
	}
	if err := o.check(); err != nil {
		return err
	}
	if *days < 1 || *days > maxDays || !(*volatility >= 0 && *volatility < 1) {
		return fmt.Errorf("-days must be from 1 to %d and -volatility a fraction below 1", maxDays)
	}
	strategy, err := strategies.New(o.strategy)
	if err != nil {
		return err
	}
	warmup := strategy.Warmup()
	all := simulator.Bars(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), warmup+*days*24, 100, *volatility, *seed)
	fmt.Fprintf(out, "%s on SIMULATED prices, seed %d\n", o.strategy, *seed)
	return printBacktest(o, "SIMULATED", strategy, all[:warmup], all[warmup:], out, errOut)
}

func printBacktest(o *options, symbol string, strategy strategies.Strategy, history, bars []models.Bar, out, errOut io.Writer) error {
	level := slog.LevelWarn
	if o.verbose {
		level = slog.LevelInfo
	}
	result, err := backtest.Run(o.engine, symbol, strategy, history, bars, newLogger(errOut, level))
	if err != nil {
		return err
	}
	return result.Report.Write(out)
}

func runPaper(ctx context.Context, args []string, out, errOut io.Writer) (err error) {
	f := flag.NewFlagSet("paper", flag.ContinueOnError)
	o := addOptions(f)
	products := f.String("products", "BTC-USD", "what to trade, separated by commas")
	every := f.Duration("every", 10*time.Second, "how often to read the price")
	duration := f.Duration("duration", 0, "stop after this long (default never)")
	data := f.String("data", "data", "folder for downloaded prices")
	path := f.String("state", filepath.Join("data", "paper.json"), "file that holds the run")
	if err := parse(f, args, errOut); err != nil {
		return err
	}
	if err := o.check(); err != nil {
		return err
	}
	if *duration < 0 {
		return errors.New("-duration cannot be negative")
	}
	if *every < time.Second {
		return errors.New("-every must be at least 1s")
	}
	cfg := paper.Config{Strategy: o.strategy, Engine: o.engine}
	for _, product := range strings.Split(*products, ",") {
		product = strings.TrimSpace(product)
		if err := coinbase.CheckProduct(product); err != nil {
			return err
		}
		cfg.Products = append(cfg.Products, product)
	}
	release, err := paper.Lock(*path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()

	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}
	market := coinbase.NewMarket(coinbase.NewClient(), filepath.Join(*data, "prices"))
	runner, err := paper.Open(ctx, *path, cfg, market, time.Now, newLogger(errOut, slog.LevelInfo))
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "paper trading %s with %s, pretend money only, press ctrl+c to stop\n", strings.Join(cfg.Products, ", "), cfg.Strategy)
	if err := runner.Run(ctx, *every); err != nil {
		return err
	}
	return printStatus(runner.State(), out)
}

func runStatus(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("status", flag.ContinueOnError)
	path := f.String("state", filepath.Join("data", "paper.json"), "file that holds the run")
	if err := parse(f, args, errOut); err != nil {
		return err
	}
	state, err := paper.Load(*path)
	if err != nil {
		return err
	}
	return printStatus(state, out)
}

func printStatus(state *paper.State, out io.Writer) error {
	fmt.Fprintf(out, "%s on %s, pretend money, prices as of %s\n", state.Config.Strategy,
		strings.Join(state.Config.Products, ", "), state.UpdatedAt.Format("2006-01-02 15:04 MST"))
	r, ok := state.Report()
	if !ok {
		_, err := fmt.Fprintln(out, "  no prices read yet")
		return err
	}
	if err := r.Write(out); err != nil {
		return err
	}
	for _, product := range state.Config.Products {
		if p := state.Engine.Positions[product]; p != nil {
			fmt.Fprintf(out, "  holding %s %s, bought at $%s, now $%s\n", p.Quantity, product,
				p.Entry.StringFixed(2), state.Engine.Prices[product].StringFixed(2))
		}
	}
	return nil
}

func newLogger(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
}
