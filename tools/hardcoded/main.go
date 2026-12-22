// Command hardcoded fails when a tracked file holds a secret, a path that only
// works on one computer, or a trading result typed in instead of computed.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type problem struct {
	line int
	what string
}

type rule struct {
	what    string
	pattern *regexp.Regexp
}

var everywhere = []rule{
	{"path that only works on one computer", regexp.MustCompile(
		`(?:^|[^\w.])/(?:Users|home)/[A-Za-z0-9_]|\b[A-Za-z]:\\+Users\\+`)},
	{"secret", regexp.MustCompile(
		`-----BEGIN [A-Z ]*PRIVATE KEY-----` +
			`|\bAKIA[0-9A-Z]{16}\b` +
			`|\bgh[pousr]_[A-Za-z0-9]{36,}\b` +
			`|\bgithub_pat_[A-Za-z0-9_]{50,}\b` +
			`|\bsk-[A-Za-z0-9_-]{20,}` +
			`|\bAIza[A-Za-z0-9_-]{35}` +
			`|\bxox[abprs]-[A-Za-z0-9-]{10,}`)},
	{"secret", regexp.MustCompile(
		`(?i)(?:api_?key|api_?secret|secret_?key|access_?token|passphrase|password|passwd)["']?\s*:?[:=]\s*["'` + "`" + `][^"'` + "`" + `\s]{8,}["'` + "`" + `]`)},
}

var (
	// resultName matches names such as totalReturn, MaxDrawdown and win_rate.
	resultName = regexp.MustCompile(`(?i)^(?:final_?|total_?|starting_?)?(?:equity|returns?|return_?percent(?:age)?|benchmark(?:_?return)?` +
		`|(?:max_?|hold_?)?drawdown|sharpe(?:_?ratio)?|wins|win_?rate|profit|pnl|(?:un)?realized(?:_?pnl)?|trades|trade_?count|fees)$`)
	dollars = regexp.MustCompile(`\$\d`)
	nonzero = regexp.MustCompile(`^[-+]?\$?[\d.,_]*[1-9][\d.,_]*%?$`)
)

func main() {
	found, err := check()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	if found > 0 {
		fmt.Printf("%d hardcoded value(s) found\n", found)
		os.Exit(1)
	}
	fmt.Println("no hardcoded results, secrets or personal paths found")
}

func check() (found int, err error) {
	listed, err := exec.Command("git", "ls-files", "-z").Output()
	if err != nil {
		return 0, fmt.Errorf("listing tracked files: %w", err)
	}
	for _, name := range strings.Split(strings.TrimRight(string(listed), "\x00"), "\x00") {
		contents, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue // deleted but not committed yet
		}
		if err != nil {
			return found, err
		}
		problems, err := scan(name, contents)
		if err != nil {
			return found, err
		}
		for _, p := range problems {
			fmt.Printf("%s:%d: %s\n", name, p.line, p.what) // never the value, as logs are public
		}
		found += len(problems)
	}
	return found, nil
}

func scan(name string, contents []byte) ([]problem, error) {
	var problems []problem
	if base := path.Base(name); base == ".env" || strings.HasPrefix(base, ".env.") && base != ".env.example" {
		problems = append(problems, problem{1, "settings file that should stay private"})
	}
	if bytes.IndexByte(contents, 0) >= 0 || !utf8.Valid(contents) {
		return problems, nil
	}
	for i, line := range strings.Split(string(contents), "\n") {
		for _, r := range everywhere {
			if r.pattern.MatchString(line) {
				problems = append(problems, problem{i + 1, r.what})
			}
		}
	}
	if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
		return problems, nil
	}
	results, err := typedResults(name, contents)
	return append(problems, results...), err
}

// typedResults reads Go code and reports results that are given a fixed value.
// Tests are left out, as they have to state the answers they expect.
func typedResults(name string, contents []byte) ([]problem, error) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, name, contents, 0)
	if err != nil {
		return nil, err
	}
	var problems []problem
	report := func(at ast.Node, what string) {
		problems = append(problems, problem{files.Position(at.Pos()).Line, what})
	}
	compare := func(target, value ast.Expr) {
		if resultName.MatchString(nameOf(target)) && isFixed(value) {
			report(value, "result typed in instead of computed")
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i := range n.Lhs {
					compare(n.Lhs[i], n.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			for i, v := range n.Values {
				if i < len(n.Names) {
					compare(n.Names[i], v)
				}
			}
		case *ast.KeyValueExpr:
			compare(n.Key, n.Value)
		case *ast.BasicLit:
			if n.Kind == token.STRING && dollars.MatchString(n.Value) {
				report(n, "dollar amount typed into the output")
			}
		}
		return true
	})
	return problems, nil
}

func nameOf(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.IndexExpr:
		return nameOf(e.Index)
	case *ast.BasicLit:
		if text, err := strconv.Unquote(e.Value); err == nil {
			return text
		}
	}
	return ""
}

// isFixed is true for a number other than zero, on its own or inside a
// conversion such as decimal.NewFromInt(5). Zero is a fair starting value.
func isFixed(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.BasicLit:
		text := e.Value
		if e.Kind == token.STRING {
			text, _ = strconv.Unquote(text)
		}
		return nonzero.MatchString(text)
	case *ast.UnaryExpr:
		return isFixed(e.X)
	case *ast.ParenExpr:
		return isFixed(e.X)
	case *ast.CallExpr:
		name := nameOf(e.Fun)
		conversion := strings.HasPrefix(name, "NewFrom") || name == "RequireFromString" || strings.HasPrefix(name, "float") || strings.HasPrefix(name, "int")
		return conversion && len(e.Args) > 0 && isFixed(e.Args[0])
	}
	return false
}
