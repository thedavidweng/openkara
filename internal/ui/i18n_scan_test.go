// Package ui_test scans view source for hard-coded English literals passed
// directly to text nodes. User-visible strings must go through tr/i18n keys.
package ui_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var englishWord = regexp.MustCompile(`[A-Za-z]{3,}`)

// allowlist covers symbols, numbers, format fragments and non-textual labels
// that never need translation.
var literalAllowlist = map[string]bool{
	"": true, " ": true, "·": true, "…": true, "—": true, "–": true, "(": true, ")": true,
	"%": true, "+": true, "-": true, "/": true, ":": true, ".": true, ",": true, "×": true,
	"OpenKara": true, "CD+G": true, "YouTube": true, "AirPlay": true, "MB": true, "GB": true,
	"512 MB": true, "1 GB": true, "2 GB": true, "4 GB": true, "8 GB": true,
}

func textNodeCall(name string) bool {
	switch name {
	case "Text", "txt", "Label", "Tooltip", "stat":
		return true
	}
	return false
}

func TestNoHardcodedEnglishInTextNodes(t *testing.T) {
	var failures []string
	err := filepath.WalkDir(".", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		scanFile(t, path, &failures)
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(failures) != 0 {
		t.Fatalf("hard-coded English literals in text nodes:\n%s", strings.Join(failures, "\n"))
	}
}

func scanFile(t *testing.T, path string, failures *[]string) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		var fnName string
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			fnName = fn.Sel.Name
		case *ast.Ident:
			fnName = fn.Name
		}
		if !textNodeCall(fnName) {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		value := strings.Trim(lit.Value, "`\"")
		if literalAllowlist[value] || !englishWord.MatchString(value) {
			return true
		}
		pos := fset.Position(lit.Pos())
		*failures = append(*failures, pos.String()+": "+value)
		return true
	})
}
