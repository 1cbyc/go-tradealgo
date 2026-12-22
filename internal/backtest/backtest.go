// Package backtest replays past bars through the engine.
package backtest

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/1cbyc/trade-algo-go/internal/report"
	"github.com/1cbyc/trade-algo-go/internal/strategies"
)

type Result struct {
	State   *engine.State
	Samples []models.Sample
	Report  report.Report
}

// Run trades bars with a strategy that has already seen history. History ends
// where bars begin and is only used to prepare the strategy.
func Run(cfg engine.Config, symbol string, strategy strategies.Strategy, history, bars []models.Bar, log *slog.Logger) (Result, error) {
	if len(bars) == 0 {
		return Result{}, errors.New("no bars to test on")
	}
	all := append(append([]models.Bar{}, history...), bars...)
	for i, bar := range all {
		if err := bar.Validate(); err != nil {
			return Result{}, err
		}
		if i > 0 && !bar.Start.After(all[i-1].Start) {
			return Result{}, fmt.Errorf("bars are out of order at %s", bar.Start)
		}
	}

	e, err := engine.New(cfg, engine.NewState(cfg.Cash), log)
	if err != nil {
		return Result{}, err
	}
	long := false
	for _, bar := range history {
		long = strategy.Update(bar.Close.InexactFloat64())
	}
	e.SetTarget(symbol, long)

	hold := engine.NewHold(cfg.Cash)
	hold.Buy(cfg, symbol, bars[0].Open)
	samples := make([]models.Sample, 0, len(bars))
	for _, bar := range bars {
		e.OnPrice(symbol, bar.Open, bar.Start)
		e.OnRange(symbol, bar.High, bar.Low, bar.Start)
		e.SetClose(symbol, bar.Close)
		e.SetTarget(symbol, strategy.Update(bar.Close.InexactFloat64()))
		samples = append(samples, models.Sample{Time: bar.End(), Equity: e.Mark(), Benchmark: hold.Equity(e.State().Prices)})
	}
	return Result{State: e.State(), Samples: samples, Report: report.New(cfg.Cash, e.State(), samples)}, nil
}
