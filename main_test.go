package main

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestSimulateIsRepeatable(t *testing.T) {
	results := map[string]bool{}
	for range 2 {
		var out strings.Builder
		if err := run(context.Background(), []string{"simulate", "-days", "60", "-short", "5", "-long", "20"}, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		results[out.String()] = true
	}
	if len(results) != 1 {
		t.Error("the same seed gave different results")
	}
}

func TestBadInputIsRefused(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none.json")
	for _, args := range [][]string{
		nil,
		{"trade"},
		{"simulate", "extra"},
		{"simulate", "-stop-loss", "5"},
		{"simulate", "-short", "9", "-long", "3"},
		{"backtest", "-days", "0"},
		{"backtest", "-until", "yesterday"},
		{"paper", "-products", "btc"},
		{"paper", "-every", "1ms"},
		{"paper", "-duration", "-1s"},
		{"simulate", "-long", "9000000000000000000"},
		{"simulate", "-days", "9000000000000000000"},
		{"status", "-state", missing},
	} {
		if err := run(context.Background(), args, io.Discard, io.Discard); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}
