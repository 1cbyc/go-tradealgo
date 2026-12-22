// Package models holds the types shared by every part of the program.
package models

import (
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

// BarLength is the length of every price bar.
const BarLength = time.Hour

// Bar is one hour of prices. Start is when the hour began, in UTC.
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

// Quote is the latest traded price.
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
	// PnL is set on sells and includes the fees of both the buy and the sell.
	PnL    decimal.Decimal `json:"pnl"`
	Reason string          `json:"reason"`
	Time   time.Time       `json:"time"`
}

type Position struct {
	Quantity decimal.Decimal `json:"quantity"`
	Entry    decimal.Decimal `json:"entry"`
	// Cost is everything paid for the position, including the buy fee.
	Cost decimal.Decimal `json:"cost"`
	// Peak is the highest price seen since the buy.
	Peak     decimal.Decimal `json:"peak"`
	OpenedAt time.Time       `json:"opened_at"`
}

// Sample is the account value at one moment, beside buying and holding.
type Sample struct {
	Time      time.Time       `json:"time"`
	Equity    decimal.Decimal `json:"equity"`
	Benchmark decimal.Decimal `json:"benchmark"`
}
