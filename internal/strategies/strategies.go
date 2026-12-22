// Package strategies turns a stream of closing prices into a wanted position.
package strategies

import (
	"fmt"
	"math"
)

// Strategy is fed each closing price once, in order, and says whether it wants
// to hold the asset. It never sees the portfolio, so its signals depend only on
// market prices.
type Strategy interface {
	Update(close float64) (long bool)
	// Warmup is how many earlier bars it should be fed before it is trusted.
	Warmup() int
}

// Settings choose a strategy. Short is unused by reversion, Entry only used by it.
type Settings struct {
	Name  string  `json:"name"`
	Short int     `json:"short,omitempty"`
	Long  int     `json:"long"`
	Entry float64 `json:"entry,omitempty"`
}

// maxWindow is over eleven years of hours.
const maxWindow = 100_000

// Names lists every strategy New accepts.
var Names = []string{"sma", "ema", "reversion"}

func New(s Settings) (Strategy, error) {
	if s.Long > maxWindow {
		return nil, fmt.Errorf("the long window can be at most %d hours, got %d", maxWindow, s.Long)
	}
	switch s.Name {
	case "sma", "ema":
		if s.Short < 1 || s.Short >= s.Long {
			return nil, fmt.Errorf("short window must be at least 1 and below the long window, got %d and %d", s.Short, s.Long)
		}
		if s.Name == "sma" {
			return &sma{short: s.Short, prices: newWindow(s.Long)}, nil
		}
		return &ema{shortSpan: s.Short, longSpan: s.Long}, nil
	case "reversion":
		if s.Long < 2 || !(s.Entry > 0) || math.IsInf(s.Entry, 0) {
			return nil, fmt.Errorf("reversion needs a window of at least 2 and a positive entry, got %d and %g", s.Long, s.Entry)
		}
		return &reversion{entry: s.Entry, prices: newWindow(s.Long)}, nil
	}
	return nil, fmt.Errorf("unknown strategy %q, choose from %v", s.Name, Names)
}

func (s Settings) String() string {
	if s.Name == "reversion" {
		return fmt.Sprintf("%s %d/%g", s.Name, s.Long, s.Entry)
	}
	return fmt.Sprintf("%s %d/%d", s.Name, s.Short, s.Long)
}

// sma holds while the short average is above the long one.
type sma struct {
	short  int
	prices *window
}

func (s *sma) Warmup() int { return s.prices.size }

func (s *sma) Update(price float64) bool {
	s.prices.add(price)
	return s.prices.full() && s.prices.mean(s.short) > s.prices.mean(s.prices.size)
}

// ema is sma with averages that favour recent prices.
type ema struct {
	shortSpan, longSpan int
	short, long         float64
	seen                int
}

// The first price fades from an average slowly, so allow five windows for it.
func (e *ema) Warmup() int { return 5 * e.longSpan }

func (e *ema) Update(price float64) bool {
	if e.seen == 0 {
		e.short, e.long = price, price
	} else {
		e.short += (price - e.short) * 2 / float64(e.shortSpan+1)
		e.long += (price - e.long) * 2 / float64(e.longSpan+1)
	}
	e.seen++
	return e.seen >= e.longSpan && e.short > e.long
}

// reversion buys when the price is entry deviations below its average and sells
// once it is back at the average.
type reversion struct {
	entry  float64
	prices *window
	long   bool
}

func (r *reversion) Warmup() int { return 5 * r.prices.size }

func (r *reversion) Update(price float64) bool {
	r.prices.add(price)
	if !r.prices.full() {
		return false
	}
	mean := r.prices.mean(r.prices.size)
	deviation := r.prices.deviation(mean)
	if deviation == 0 {
		r.long = false // a flat price is at its average
		return false
	}
	switch score := (price - mean) / deviation; {
	case score <= -r.entry:
		r.long = true
	case score >= 0:
		r.long = false
	}
	return r.long
}

// window keeps the last size values.
type window struct {
	size   int
	values []float64
	next   int
}

func newWindow(size int) *window { return &window{size: size} }

func (w *window) full() bool { return len(w.values) == w.size }

func (w *window) add(v float64) {
	if !w.full() {
		w.values = append(w.values, v)
		return
	}
	w.values[w.next] = v
	w.next = (w.next + 1) % w.size
}

// mean averages the latest n values. The window must be full.
func (w *window) mean(n int) float64 {
	sum := 0.0
	for i := 1; i <= n; i++ {
		sum += w.values[(w.next-i+w.size)%w.size]
	}
	return sum / float64(n)
}

func (w *window) deviation(mean float64) float64 {
	sum := 0.0
	for _, v := range w.values {
		sum += (v - mean) * (v - mean)
	}
	return math.Sqrt(sum / float64(w.size-1))
}
