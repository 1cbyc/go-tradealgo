// Command hardcoded fails when a tracked file holds a secret, a path that only
// works on one computer, or a trading result typed in instead of computed.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/constant"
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
	// loose finds secrets without quotes, as in .env and YAML files. In Go code
	// the same shape is an ordinary variable.
	loose = rule{"secret", regexp.MustCompile(
		`(?i)^\s*(?:export\s+|-\s+)?["']?[\w-]*(?:api_?key|api_?secret|secret_?key|access_?token|passphrase|password|passwd)["']?\s*[:=]\s*[a-z0-9][\w+/=.-]{7,}\s*(?:#.*)?$`)}
	dollars = regexp.MustCompile(`\$\d`)
	nonzero = regexp.MustCompile(`^[-+]?\$?[\d.,_]*[1-9][\d.,_]*%?$`) // a number written as text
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
	code := strings.HasSuffix(name, ".go")
	rules := everywhere
	if !code {
		rules = append(rules[:len(rules):len(rules)], loose)
	}
	for i, line := range strings.Split(string(contents), "\n") {
		for _, r := range rules {
			if r.pattern.MatchString(line) {
				problems = append(problems, problem{i + 1, r.what})
			}
		}
	}
	if !code || strings.HasSuffix(name, "_test.go") {
		return problems, nil
	}
	results, err := typedResults(name, contents)
	return append(problems, results...), err
}

// typedResults reads Go code and reports results that are given a fixed value,
// and secrets joined together from pieces. Tests are left out, as they have to
// state the answers they expect.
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
	known := constants{}
	ast.Inspect(file, func(n ast.Node) bool {
		if d, ok := n.(*ast.GenDecl); ok && d.Tok == token.CONST {
			for _, spec := range d.Specs {
				spec := spec.(*ast.ValueSpec)
				for i, v := range spec.Values {
					known[spec.Names[i].Name] = v
				}
			}
		}
		return true
	})
	compare := func(name string, value ast.Expr) {
		if resultName.MatchString(name) && known.fixed(value) {
			report(value, "result typed in instead of computed")
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i := range n.Lhs {
					compare(nameOf(n.Lhs[i]), n.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			for i, v := range n.Values {
				if i < len(n.Names) {
					compare(n.Names[i].Name, v)
				}
			}
		case *ast.KeyValueExpr:
			compare(nameOf(n.Key), n.Value)
		case *ast.FuncDecl:
			if n.Body != nil {
				ast.Inspect(n.Body, func(inner ast.Node) bool {
					switch inner := inner.(type) {
					case *ast.FuncLit:
						return false // its returns are its own
					case *ast.ReturnStmt:
						for _, v := range inner.Results {
							compare(n.Name.Name, v)
						}
					}
					return true
				})
			}
		case *ast.BinaryExpr:
			if joined := known.value(n, 0); joined.Kind() == constant.String {
				for _, r := range everywhere {
					if r.pattern.MatchString(constant.StringVal(joined)) {
						report(n, r.what)
					}
				}
				return false
			}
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
		if key, ok := e.Index.(*ast.BasicLit); ok && key.Kind == token.STRING {
			return nameOf(key)
		}
		return nameOf(e.X)
	case *ast.BasicLit:
		if text, err := strconv.Unquote(e.Value); err == nil {
			return text
		}
	}
	return ""
}

// constants are the ones declared in a file, by name.
type constants map[string]ast.Expr

// fixed is true for a number other than zero. Zero is a fair starting value.
func (c constants) fixed(e ast.Expr) bool {
	switch v := c.value(e, 0); v.Kind() {
	case constant.Int, constant.Float:
		return constant.Sign(v) != 0
	case constant.String:
		return nonzero.MatchString(constant.StringVal(v))
	}
	return false
}

// value works out an expression made only of constants, or gives Unknown.
func (c constants) value(e ast.Expr, depth int) constant.Value {
	unknown := constant.MakeUnknown()
	if depth > 100 {
		return unknown // constants that refer to each other do not compile anyway
	}
	switch e := e.(type) {
	case *ast.BasicLit:
		return constant.MakeFromLiteral(e.Value, e.Kind, 0)
	case *ast.Ident:
		if declared, ok := c[e.Name]; ok {
			return c.value(declared, depth+1)
		}
	case *ast.ParenExpr:
		return c.value(e.X, depth+1)
	case *ast.UnaryExpr:
		if v := c.value(e.X, depth+1); isNumber(v) && (e.Op == token.SUB || e.Op == token.ADD) {
			return constant.UnaryOp(e.Op, v, 0)
		}
	case *ast.BinaryExpr:
		x, y := c.value(e.X, depth+1), c.value(e.Y, depth+1)
		if e.Op == token.ADD && x.Kind() == constant.String && y.Kind() == constant.String {
			return constant.BinaryOp(x, e.Op, y)
		}
		if !isNumber(x) || !isNumber(y) || e.Op == token.QUO && constant.Sign(y) == 0 {
			return unknown
		}
		switch e.Op {
		case token.ADD, token.SUB, token.MUL, token.QUO:
			return constant.BinaryOp(x, e.Op, y)
		}
	case *ast.CallExpr:
		name := nameOf(e.Fun)
		if len(e.Args) > 0 && (strings.HasPrefix(name, "NewFrom") || name == "RequireFromString" || strings.HasPrefix(name, "float") || strings.HasPrefix(name, "int")) {
			return c.value(e.Args[0], depth+1)
		}
	}
	return unknown
}

func isNumber(v constant.Value) bool {
	return v.Kind() == constant.Int || v.Kind() == constant.Float
}
