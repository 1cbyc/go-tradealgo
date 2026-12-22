package coinbase

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var midnight = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

// server answers candle requests, newest first as Coinbase does, and counts them.
func server(t *testing.T, requests *int) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests++
		start, err1 := time.Parse(time.RFC3339, r.URL.Query().Get("start"))
		end, err2 := time.Parse(time.RFC3339, r.URL.Query().Get("end"))
		if err1 != nil || err2 != nil || end.Sub(start) >= 300*time.Hour {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		var rows []string
		for at := end; !at.Before(start); at = at.Add(-time.Hour) {
			rows = append(rows, fmt.Sprintf("[%d,9,12,10,11.5,3.25]", at.Unix()))
		}
		fmt.Fprintf(w, "[%s]", strings.Join(rows, ","))
	}))
	t.Cleanup(s.Close)
	return &Client{base: s.URL, http: s.Client(), backoff: time.Millisecond}
}

func TestBarsArePagedSavedAndExtended(t *testing.T) {
	requests := 0
	market := NewMarket(server(t, &requests), t.TempDir())
	get := func(from, to, wantRequests int) {
		t.Helper()
		requests = 0
		bars, err := market.Bars(context.Background(), "BTC-USD", midnight.Add(time.Duration(from)*time.Hour), midnight.Add(time.Duration(to)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if len(bars) != to-from || requests != wantRequests {
			t.Fatalf("got %d bars in %d requests, want %d in %d", len(bars), requests, to-from, wantRequests)
		}
		for i, bar := range bars {
			if !bar.Start.Equal(midnight.Add(time.Duration(from+i) * time.Hour)) {
				t.Fatalf("bar %d starts at %s", i, bar.Start)
			}
		}
		if b := bars[0]; b.Low.String() != "9" || b.High.String() != "12" || b.Open.String() != "10" || b.Close.String() != "11.5" {
			t.Fatalf("columns are mixed up: %+v", b)
		}
	}
	get(100, 800, 3)
	get(100, 800, 0)
	get(150, 810, 1)
	get(90, 810, 1)
	get(90, 810, 0)
}

func TestRetriesOnlyWhatCanRecover(t *testing.T) {
	for status, want := range map[int]int{http.StatusTooManyRequests: attempts, http.StatusBadGateway: attempts, http.StatusNotFound: 1} {
		requests := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			w.WriteHeader(status)
		}))
		client := &Client{base: s.URL, http: s.Client(), backoff: time.Millisecond}
		if _, err := client.Quote(context.Background(), "BTC-USD"); err == nil || requests != want {
			t.Errorf("status %d: %d requests, want %d, error %v", status, requests, want, err)
		}
		s.Close()
	}
}

func TestQuoteRejectsUnusableAnswers(t *testing.T) {
	for body, ok := range map[string]bool{
		`{"price":"101.5","time":"2025-01-01T00:00:00Z"}`: true,
		`{"price":"0","time":"2025-01-01T00:00:00Z"}`:     false,
		`{"price":"101.5"}`:                               false,
		`{}`:                                              false,
		`oops`:                                            false,
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		client := &Client{base: s.URL, http: s.Client(), backoff: time.Millisecond}
		quote, err := client.Quote(context.Background(), "BTC-USD")
		if (err == nil) != ok || ok && quote.Price.String() != "101.5" {
			t.Errorf("%s: got %+v, %v", body, quote, err)
		}
		s.Close()
	}
}

func TestProductNamesCannotEscapeTheFolder(t *testing.T) {
	for _, name := range []string{"", "../x", "BTC/USD", "btc-usd", "BTC-USD?x=1"} {
		if CheckProduct(name) == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}

func TestDamagedFileIsReported(t *testing.T) {
	for _, text := range []string{
		"time,low,high,open,close,volume\n1,2,3\n",
		"1735689600,9,12,10,11.5,3.25\n1735693200,9,12,10,11.5,3.25\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "BTC-USD-1h.csv"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		requests := 0
		if _, err := NewMarket(server(t, &requests), dir).Bars(context.Background(), "BTC-USD", midnight, midnight.Add(time.Hour)); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestUnfinishedBarsAreNeverSaved(t *testing.T) {
	requests := 0
	market := NewMarket(server(t, &requests), t.TempDir())
	now := time.Now().UTC().Truncate(time.Hour)
	if _, err := market.Bars(context.Background(), "BTC-USD", now.Add(-time.Hour), now.Add(time.Hour)); err == nil || requests != 0 {
		t.Errorf("got %v after %d requests", err, requests)
	}
}
