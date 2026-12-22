package strategies

import (
	"slices"
	"testing"
)

func feed(t *testing.T, s Settings, prices ...float64) []bool {
	t.Helper()
	strategy, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	var out []bool
	for _, p := range prices {
		out = append(out, strategy.Update(p))
	}
	return out
}

func check(t *testing.T, got []bool, want ...bool) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestSMAFollowsMarketPrices(t *testing.T) {
	got := feed(t, Settings{Name: "sma", Short: 2, Long: 3}, 5, 4, 3, 2, 3, 5, 7, 5, 2, 1)
	check(t, got, false, false, false, false, false, true, true, true, false, false)
}

func TestEMAWaitsThenFollowsTheTrend(t *testing.T) {
	got := feed(t, Settings{Name: "ema", Short: 1, Long: 3}, 1, 2, 3, 4, 1)
	check(t, got, false, false, true, true, false)
}

func TestReversionBuysTheDipAndSellsAtTheAverage(t *testing.T) {
	got := feed(t, Settings{Name: "reversion", Long: 4, Entry: 1}, 10, 11, 10, 11, 8, 9, 11)
	check(t, got, false, false, false, false, true, true, false)
}

func TestReversionIgnoresAFlatMarket(t *testing.T) {
	check(t, feed(t, Settings{Name: "reversion", Long: 2, Entry: 1}, 5, 5, 5), false, false, false)
}

func TestReversionSellsWhenThePriceGoesFlat(t *testing.T) {
	check(t, feed(t, Settings{Name: "reversion", Long: 3, Entry: 1}, 10, 10, 8, 8, 8), false, false, true, true, false)
}

func TestBadSettingsAreRejected(t *testing.T) {
	for _, s := range []Settings{
		{Name: "magic", Short: 1, Long: 2},
		{Name: "sma", Short: 0, Long: 2},
		{Name: "ema", Short: 3, Long: 3},
		{Name: "reversion", Long: 1, Entry: 1},
		{Name: "reversion", Long: 5},
		{Name: "sma", Short: 1, Long: maxWindow + 1},
	} {
		if _, err := New(s); err == nil {
			t.Errorf("%+v was accepted", s)
		}
	}
}
