// Package coinbase reads public prices from Coinbase. It needs no account and
// cannot place orders.
package coinbase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/shopspring/decimal"
)

const (
	apiURL         = "https://api.exchange.coinbase.com"
	barsPerRequest = 300
	attempts       = 4
	maxResponse    = 4 << 20
)

var productPattern = regexp.MustCompile(`^[A-Z0-9]+-[A-Z0-9]+$`)

// CheckProduct rejects names that are not like BTC-USD.
func CheckProduct(product string) error {
	if !productPattern.MatchString(product) {
		return fmt.Errorf("%q is not a product name like BTC-USD", product)
	}
	return nil
}

type Client struct {
	base    string
	http    *http.Client
	backoff time.Duration
}

func NewClient() *Client {
	return &Client{base: apiURL, http: &http.Client{Timeout: 20 * time.Second}, backoff: time.Second}
}

// Quote returns the latest trade.
func (c *Client) Quote(ctx context.Context, product string) (models.Quote, error) {
	if err := CheckProduct(product); err != nil {
		return models.Quote{}, err
	}
	var body struct {
		Price decimal.Decimal `json:"price"`
		Time  time.Time       `json:"time"`
	}
	if err := c.get(ctx, "/products/"+product+"/ticker", nil, &body); err != nil {
		return models.Quote{}, err
	}
	if !body.Price.IsPositive() || body.Time.IsZero() {
		return models.Quote{}, fmt.Errorf("%s ticker has no usable price", product)
	}
	return models.Quote{Price: body.Price, Time: body.Time.UTC()}, nil
}

// fetchBars returns the bars that start in [start, end), oldest first. Coinbase
// leaves out hours in which nothing traded.
func (c *Client) fetchBars(ctx context.Context, product string, start, end time.Time) ([]models.Bar, error) {
	var bars []models.Bar
	for start.Before(end) {
		last := start.Add((barsPerRequest - 1) * models.BarLength)
		if !last.Before(end) {
			last = end.Add(-models.BarLength)
		}
		query := url.Values{
			"granularity": {fmt.Sprint(int(models.BarLength.Seconds()))},
			"start":       {start.Format(time.RFC3339)},
			"end":         {last.Format(time.RFC3339)},
		}
		var rows [][]json.Number
		if err := c.get(ctx, "/products/"+product+"/candles", query, &rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			bar, err := parseRow(row)
			if err != nil {
				return nil, fmt.Errorf("%s candle: %w", product, err)
			}
			if !bar.Start.Before(start) && !bar.Start.After(last) {
				bars = append(bars, bar)
			}
		}
		start = last.Add(models.BarLength)
	}
	sort.Slice(bars, func(i, j int) bool { return bars[i].Start.Before(bars[j].Start) })
	return bars, nil
}

// parseRow reads time, low, high, open, close, volume.
func parseRow[T ~string](row []T) (models.Bar, error) {
	if len(row) != 6 {
		return models.Bar{}, fmt.Errorf("expected 6 values, got %d", len(row))
	}
	seconds, err := json.Number(row[0]).Int64()
	if err != nil {
		return models.Bar{}, err
	}
	var values [5]decimal.Decimal
	for i := range values {
		if values[i], err = decimal.NewFromString(string(row[i+1])); err != nil {
			return models.Bar{}, err
		}
	}
	bar := models.Bar{
		Start: time.Unix(seconds, 0).UTC(),
		Low:   values[0], High: values[1], Open: values[2], Close: values[3], Volume: values[4],
	}
	return bar, bar.Validate()
}

// get retries when the network, the rate limit or the server is at fault.
func (c *Client) get(ctx context.Context, path string, query url.Values, into any) error {
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.backoff << (attempt - 1)):
			}
		}
		var retry bool
		if retry, err = c.try(ctx, path, query, into); err == nil || !retry {
			return err
		}
	}
	return err
}

func (c *Client) try(ctx context.Context, path string, query url.Values, into any) (retry bool, err error) {
	address := c.base + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return false, err
	}
	request.Header.Set("User-Agent", "price-loader/1.0")
	response, err := c.http.Do(request)
	if err != nil {
		return ctx.Err() == nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponse))
	if err != nil {
		return ctx.Err() == nil, err
	}
	if response.StatusCode != http.StatusOK {
		retry = response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500
		return retry, fmt.Errorf("coinbase answered %s for %s", response.Status, path)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return false, errors.Join(fmt.Errorf("coinbase sent an unreadable answer for %s", path), err)
	}
	return false, nil
}
