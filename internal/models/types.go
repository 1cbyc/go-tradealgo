package models

import (
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

const BarLength = time.Hour

type Bar struct {
	Start  time.Time
	Open   decimal.Decimal
	High   decimal.Decimal
	Low    decimal.Decimal
	Close  decimal.Decimal
	Volume decimal.Decimal
}

func (b Bar) End() time.Time { return b.Start.Add(BarLength) }

func (b Bar) Validate() error {
	if !b.Low.IsPositive() {
		return fmt.Errorf("bar %s has a price that is not positive", b.Start.Format(time.RFC3339))
	}
	if b.Low.GreaterThan(decimal.Min(b.Open, b.Close)) || b.High.LessThan(decimal.Max(b.Open, b.Close)) {
		return fmt.Errorf("bar %s is outside its own low and high", b.Start.Format(time.RFC3339))
	}
	return nil
}

type Quote struct {
	Price decimal.Decimal
	Time  time.Time
}

type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

type Trade struct {
	Symbol   string          `json:"symbol"`
	Side     Side            `json:"side"`
	Quantity decimal.Decimal `json:"quantity"`
	Price    decimal.Decimal `json:"price"`
	Fee      decimal.Decimal `json:"fee"`
	PnL      decimal.Decimal `json:"pnl"`
	Reason   string          `json:"reason"`
	Time     time.Time       `json:"time"`
}

type Position struct {
	Quantity decimal.Decimal `json:"quantity"`
	Entry    decimal.Decimal `json:"entry"`
	Cost     decimal.Decimal `json:"cost"`
	Peak     decimal.Decimal `json:"peak"`
	OpenedAt time.Time       `json:"opened_at"`
}

type Sample struct {
	Time      time.Time       `json:"time"`
	Equity    decimal.Decimal `json:"equity"`
	Benchmark decimal.Decimal `json:"benchmark"`
}
