// Package simulator makes up prices, for trying things out without a network.
package simulator

import (
	"math"
	"math/rand"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/shopspring/decimal"
)

// ticksPerBar is how many moves make up one bar, which gives it a high and low.
const ticksPerBar = 12

// lowest keeps a long fall from rounding to a price of zero.
const lowest = 1e-6

// Bars returns count bars of a random walk. Volatility is the typical move per
// bar as a fraction, so 0.01 is 1%. The same seed always gives the same prices.
func Bars(start time.Time, count int, price, volatility float64, seed int64) []models.Bar {
	random := rand.New(rand.NewSource(seed))
	start = start.UTC()
	step := volatility / math.Sqrt(ticksPerBar)
	bars := make([]models.Bar, 0, count)
	for i := 0; i < count; i++ {
		open, high, low := price, price, price
		for t := 0; t < ticksPerBar; t++ {
			price = math.Max(price*math.Exp(step*random.NormFloat64()-step*step/2), lowest)
			high, low = math.Max(high, price), math.Min(low, price)
		}
		bars = append(bars, models.Bar{
			Start:  start.Add(time.Duration(i) * models.BarLength),
			Open:   decimal.NewFromFloat(open),
			High:   decimal.NewFromFloat(high),
			Low:    decimal.NewFromFloat(low),
			Close:  decimal.NewFromFloat(price),
			Volume: decimal.NewFromInt(random.Int63n(1000) + 1),
		})
	}
	return bars
}
