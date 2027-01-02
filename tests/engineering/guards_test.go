package engineering_test

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const allowlistPath = "docs/roadmap/engineering-guard-allowlist.json"

type allowlist struct {
	Locks      map[string]int `json:"locks"`
	Goroutines map[string]int `json:"goroutines"`
	Tickers    map[string]int `json:"tickers"`
}

var lockPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bpg_advisory_[a-z_]+\b`),
	regexp.MustCompile(`(?i)\bfor\s+update\b`),
	regexp.MustCompile(`(?i)\bfor\s+no\s+key\s+update\b`),
	regexp.MustCompile(`(?i)\bskip\s+locked\b`),
	regexp.MustCompile(`\bclause\.Locking\b`),
}

type inventory struct {
	allowlist
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func addCounts(m map[string]int, file string, n int) {
	if n <= 0 {
		return
	}
	m[file] = n
}

// stripComments removes Go comments while keeping string and rune literals
// intact, because SQL lock constructs live inside string literals.
func stripComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	const (
		normal = iota
		lineComment
		blockComment
		interpreted
		raw
		runeLit
	)
	state := normal
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		var next byte
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch state {
		case normal:
			switch {
			case c == '/' && next == '/':
				state = lineComment
				i++
			case c == '/' && next == '*':
				state = blockComment
				i++
			case c == '"':
				state = interpreted
				b.WriteByte(c)
			case c == '`':
				state = raw
				b.WriteByte(c)
			case c == '\'':
				state = runeLit
				b.WriteByte(c)
			default:
				b.WriteByte(c)
			}
		case lineComment:
			if c == '\n' {
				state = normal
				b.WriteByte(c)
			}
		case blockComment:
			if c == '*' && next == '/' {
				state = normal
				i++
			} else if c == '\n' {
				b.WriteByte(c)
			}
		case interpreted:
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				state = normal
			}
		case raw:
			b.WriteByte(c)
			if c == '`' {
				state = normal
			}
		case runeLit:
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '\'' {
				state = normal
			}
		}
	}
	return b.String()
}

func scanRepo(t *testing.T, root string) inventory {
	t.Helper()
	inv := inventory{
		allowlist: allowlist{
			Locks: map[string]int{}, Goroutines: map[string]int{}, Tickers: map[string]int{},
		},
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", "graphify-out":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		cleaned := stripComments(string(src))
		locks := 0
		for _, re := range lockPatterns {
			locks += len(re.FindAllString(cleaned, -1))
		}
		addCounts(inv.Locks, rel, locks)

		file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parse %s: %w", rel, err)
		}
		gos, tickers := 0, 0
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.GoStmt:
				gos++
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" &&
						(sel.Sel.Name == "NewTicker" || sel.Sel.Name == "Tick") {
						tickers++
					}
				}
			}
			return true
		})
		addCounts(inv.Goroutines, rel, gos)
		addCounts(inv.Tickers, rel, tickers)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func readAllowlist(t *testing.T, path string) allowlist {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return allowlist{Locks: map[string]int{}, Goroutines: map[string]int{}, Tickers: map[string]int{}}
	}
	if err != nil {
		t.Fatal(err)
	}
	var a allowlist
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if a.Locks == nil {
		a.Locks = map[string]int{}
	}
	if a.Goroutines == nil {
		a.Goroutines = map[string]int{}
	}
	if a.Tickers == nil {
		a.Tickers = map[string]int{}
	}
	return a
}

func writeAllowlist(t *testing.T, path string, inv inventory) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	sortMap := func(m map[string]int) map[string]int {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(map[string]int, len(m))
		for _, k := range keys {
			out[k] = m[k]
		}
		return out
	}
	out := allowlist{
		Locks: sortMap(inv.Locks), Goroutines: sortMap(inv.Goroutines), Tickers: sortMap(inv.Tickers),
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func compare(t *testing.T, category string, got, allowed map[string]int) {
	t.Helper()
	files := map[string]bool{}
	for f := range got {
		files[f] = true
	}
	for f := range allowed {
		files[f] = true
	}
	names := make([]string, 0, len(files))
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		g, a := got[f], allowed[f]
		if g == a {
			continue
		}
		if g > a {
			t.Errorf("new %s in %s: found %d, allowlisted %d (remove it or add only after P0-01 inventory approval)", category, f, g, a)
		} else {
			t.Errorf("stale %s allowlist for %s: found %d, allowlisted %d (run UPDATE_ENGINEERING_ALLOWLIST=1 go test ./tests/engineering)", category, f, g, a)
		}
	}
}

func TestEngineeringGuards(t *testing.T) {
	root := moduleRoot(t)
	path := filepath.Join(root, allowlistPath)
	inv := scanRepo(t, root)
	if os.Getenv("UPDATE_ENGINEERING_ALLOWLIST") == "1" {
		writeAllowlist(t, path, inv)
		return
	}
	allowed := readAllowlist(t, path)
	compare(t, "database lock", inv.Locks, allowed.Locks)
	compare(t, "bare goroutine", inv.Goroutines, allowed.Goroutines)
	compare(t, "in-process ticker", inv.Tickers, allowed.Tickers)
}
