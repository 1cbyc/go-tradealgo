package simulator

import (
	"math"
	"reflect"
	"testing"
	"time"
)

func TestBarsAreRepeatableAndValid(t *testing.T) {
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	a, b, other := Bars(start, 5000, 100, 0.01, 7), Bars(start, 5000, 100, 0.01, 7), Bars(start, 5000, 100, 0.01, 8)
	sum := 0.0
	for i := range a {
		if err := a[i].Validate(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a[i], b[i]) {
			t.Fatal("the same seed gave different prices")
		}
		move := math.Log(a[i].Close.InexactFloat64() / a[i].Open.InexactFloat64())
		sum += move * move
	}
	if a[0].Close.Equal(other[0].Close) {
		t.Error("another seed gave the same price")
	}
	if typical := math.Sqrt(sum / float64(len(a))); math.Abs(typical-0.01) > 0.001 {
		t.Errorf("typical move is %.4f, want about 0.01", typical)
	}
}

func TestAWildMarketNeverReachesZero(t *testing.T) {
	for _, bar := range Bars(time.Now(), 20_000, 100, 0.9, 1) {
		if err := bar.Validate(); err != nil {
			t.Fatal(err)
		}
		if bar.Start.Location() != time.UTC {
			t.Fatal("bars are not in UTC")
		}
	}
}
