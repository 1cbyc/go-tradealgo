package coinbase

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/models"
)

var header = []string{"time", "low", "high", "open", "close", "volume"}

// Market is a Client that keeps the bars it downloads in dir, so later runs
// only fetch new hours.
type Market struct {
	*Client
	dir string
}

func NewMarket(client *Client, dir string) *Market { return &Market{Client: client, dir: dir} }

// Bars returns the bars that start in [start, end), oldest first. End must not
// be later than the current hour, or an unfinished bar would be saved.
func (m *Market) Bars(ctx context.Context, product string, start, end time.Time) ([]models.Bar, error) {
	if err := CheckProduct(product); err != nil {
		return nil, err
	}
	if end.After(time.Now()) {
		return nil, fmt.Errorf("cannot read bars up to %s, which has not happened yet", end.Format(time.RFC3339))
	}
	path := filepath.Join(m.dir, product+"-1h.csv")
	saved, err := readBars(path)
	if err != nil {
		return nil, fmt.Errorf("reading saved prices (delete %s to download them again): %w", path, err)
	}

	bars, changed := saved, false
	if len(saved) == 0 {
		if bars, err = m.fetchBars(ctx, product, start, end); err != nil {
			return nil, err
		}
		changed = len(bars) > 0
	} else {
		earlier, err := m.fetchBars(ctx, product, start, saved[0].Start)
		if err != nil {
			return nil, err
		}
		later, err := m.fetchBars(ctx, product, saved[len(saved)-1].End(), end)
		if err != nil {
			return nil, err
		}
		bars = append(append(earlier, saved...), later...)
		changed = len(earlier)+len(later) > 0
	}
	if changed {
		if err := writeBars(path, bars); err != nil {
			return nil, fmt.Errorf("saving prices: %w", err)
		}
	}

	var wanted []models.Bar
	for _, bar := range bars {
		if !bar.Start.Before(start) && bar.Start.Before(end) {
			wanted = append(wanted, bar)
		}
	}
	return wanted, nil
}

func readBars(path string) ([]models.Bar, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return nil, err
	}
	var bars []models.Bar
	for i, row := range rows {
		if i == 0 {
			if !slices.Equal(row, header) {
				return nil, errors.New("line 1 is not the expected header")
			}
			continue
		}
		bar, err := parseRow(row)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if len(bars) > 0 && !bar.Start.After(bars[len(bars)-1].Start) {
			return nil, fmt.Errorf("line %d is out of order", i+1)
		}
		bars = append(bars, bar)
	}
	return bars, nil
}

func writeBars(path string, bars []models.Bar) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "prices-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	w := csv.NewWriter(file)
	rows := [][]string{header}
	for _, b := range bars {
		rows = append(rows, []string{
			strconv.FormatInt(b.Start.Unix(), 10),
			b.Low.String(), b.High.String(), b.Open.String(), b.Close.String(), b.Volume.String(),
		})
	}
	if err := errors.Join(w.WriteAll(rows), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
