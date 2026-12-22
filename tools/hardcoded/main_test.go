package main

import (
	"strings"
	"testing"
)

// Planted secrets and paths are split so that this file passes the check itself.
var (
	token36 = "gh" + "p_" + strings.Repeat("a", 36)
	home    = "/Us" + "ers/someone"
)

func body(line string) string { return "package x\n\nfunc f() {\n" + line + "\n}\n" }

func TestCatches(t *testing.T) {
	for _, tt := range []struct{ file, text string }{
		{"a.go", body(`totalReturn := 0.42`)},
		{"a.go", body(`r.Sharpe = 2.1`)},
		{"a.go", body(`r.MaxDrawdown = -0.05`)},
		{"a.go", body(`r := Report{Return: 0.42}`)},
		{"a.go", body(`m := map[string]float64{"win_rate": 0.61}`)},
		{"a.go", body(`r.Realized = decimal.NewFromInt(500)`)},
		{"a.go", body(`equity := decimal.RequireFromString("12480.50")`)},
		{"a.go", body(`profit := "24.8%"`)},
		{"a.go", body(`fmt.Println("account is $12,480.50")`)},
		{"a.go", "package x\n\nconst finalEquity = 12_500\n"},
		{"a.go", body(`apiKey := "abcd` + `1234efgh"`)},
		{"a.go", body(`totalReturn := 0.4 + 0.02`)},
		{"a.go", body("const best = 2.4\nsharpe := best")},
		{"a.go", body(`profit := 1e-3`)},
		{"a.go", body(`trades := 0x10`)},
		{"a.go", body(`equity[0] = 0.42`)},
		{"a.go", "package x\n\nfunc sharpe() float64 { return 1.23 }\n"},
		{"a.go", body("x := \"gh\" +\n\"p_" + strings.Repeat("a", 36) + `"`)},
		{"config.yml", "token: " + token36},
		{"config.yml", "api_" + "key: abcdefghijk"},
		{"env.sh", "export API_" + "KEY=abcdefghijk"},
		{"a.txt", "AK" + "IA" + strings.Repeat("A", 16)},
		{"a.txt", "github" + "_pat_" + strings.Repeat("a", 60)},
		{"a.txt", "s" + "k-" + strings.Repeat("a", 24)},
		{"a.txt", "AI" + "za" + strings.Repeat("a", 35)},
		{"a.txt", "xo" + "xb-" + strings.Repeat("1", 12)},
		{"a_test.go", "package x\n\n// " + token36},
		{"key.txt", "-----BEGIN " + "PRIVATE KEY-----"},
		{"README.md", "cd " + home + "/project"},
		{"run.sh", "HOME=" + home},
		{"notes.txt", `C:\Us` + `ers\someone`},
		{".env", "A=1"},
	} {
		if problems, err := scan(tt.file, []byte(tt.text)); err != nil || len(problems) == 0 {
			t.Errorf("missed in %s: %s (error %v)", tt.file, tt.text, err)
		}
	}
}

func TestAllows(t *testing.T) {
	for _, tt := range []struct{ file, text string }{
		{"a.go", body(`sum, wins := 0.0, 0`)},
		{"a.go", body(`r.Return = change(cash, equity)`)},
		{"a.go", body(`r.Trades = len(trades)`)},
		{"a.go", body(`if trades == 3 { return }`)},
		{"a.go", body(`maxPosition, feeRate := 5000, 0.001`)},
		{"a.go", body(`row("account", "$%s", equity)`)},
		{"a.go", body(`apiKey := os.Getenv("API_KEY")`)},
		{"a.go", "package x\n\nfunc drawdown() float64 { return 0 }\n"},
		{"a.go", body(`password := readPassword`)},
		{"ci.yml", "password: ${{ secrets.PASSWORD }}"},
		{"a_test.go", body(`want := Report{Return: 0.42}`)},
		{"README.md", "It starts with $10,000. See https://example.com/home/page"},
		{".env.example", "API_KEY="},
	} {
		if problems, err := scan(tt.file, []byte(tt.text)); err != nil || len(problems) > 0 {
			t.Errorf("flagged in %s: %s (%v, error %v)", tt.file, tt.text, problems, err)
		}
	}
}
