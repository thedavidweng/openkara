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

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/i18n"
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
	case "Text", "txt", "Textf", "Label", "Tooltip", "Description", "RoleDescription", "Error", "Announce", "Placeholder", "stat", "Button":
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

func stringLiterals(expr ast.Expr) []*ast.BasicLit {
	var out []*ast.BasicLit
	var walk func(ast.Expr)
	walk = func(expr ast.Expr) {
		switch x := expr.(type) {
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				out = append(out, x)
			}
		case *ast.BinaryExpr:
			walk(x.X)
			walk(x.Y)
		case *ast.ParenExpr:
			walk(x.X)
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(x.Args) != 0 {
				walk(x.Args[0])
			}
		}
	}
	walk(expr)
	return out
}

func scanCompositeLiterals(file *ast.File, fset *token.FileSet, failures *[]string) {
	ast.Inspect(file, func(node ast.Node) bool {
		lit, ok := node.(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || (key.Name != "AriaLabel" && key.Name != "Tooltip" && key.Name != "Label" && key.Name != "Placeholder") {
				continue
			}
			for _, str := range stringLiterals(kv.Value) {
				value := strings.Trim(str.Value, "`\"")
				if literalAllowlist[value] || !englishWord.MatchString(value) {
					continue
				}
				*failures = append(*failures, fset.Position(str.Pos()).String()+": "+value)
			}
		}
		return true
	})
}

func isTranslationCall(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name == "tr"
	case *ast.SelectorExpr:
		return fn.Sel.Name == "T"
	}
	return false
}

func containsTranslationCall(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(node ast.Node) bool {
		if call, ok := node.(*ast.CallExpr); ok && isTranslationCall(call) {
			found = true
		}
		return !found
	})
	return found
}

func isLocaleGet(call *ast.CallExpr) bool {
	get, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || get.Sel.Name != "Get" {
		return false
	}
	locale, ok := get.X.(*ast.SelectorExpr)
	return ok && locale.Sel.Name == "Locale"
}

func localeReadingFunctionRanges(file *ast.File) [][2]token.Pos {
	var ranges [][2]token.Pos
	ast.Inspect(file, func(node ast.Node) bool {
		fn, ok := node.(*ast.FuncLit)
		if !ok {
			return true
		}
		readsLocale := false
		ast.Inspect(fn.Body, func(inner ast.Node) bool {
			if inner != fn.Body {
				if nested, ok := inner.(*ast.FuncLit); ok && nested != fn {
					return false
				}
			}
			if call, ok := inner.(*ast.CallExpr); ok && isLocaleGet(call) {
				readsLocale = true
			}
			return !readsLocale
		})
		if readsLocale {
			ranges = append(ranges, [2]token.Pos{fn.Pos(), fn.End()})
		}
		return true
	})
	return ranges
}

func copyDebugFunctionRanges(file *ast.File) [][2]token.Pos {
	var ranges [][2]token.Pos
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "copyDebugInfo" {
			ranges = append(ranges, [2]token.Pos{fn.Pos(), fn.End()})
		}
	}
	return ranges
}

func inRanges(pos token.Pos, ranges [][2]token.Pos) bool {
	for _, r := range ranges {
		if pos >= r[0] && pos <= r[1] {
			return true
		}
	}
	return false
}

func scanFrozenTranslatedConcatenations(file *ast.File, fset *token.FileSet, failures *[]string) {
	reactiveRanges := localeReadingFunctionRanges(file)
	clipboardRanges := copyDebugFunctionRanges(file)
	ast.Inspect(file, func(node ast.Node) bool {
		expr, ok := node.(*ast.BinaryExpr)
		if !ok || expr.Op != token.ADD || (!containsTranslationCall(expr.X) && !containsTranslationCall(expr.Y)) {
			return true
		}
		if inRanges(expr.Pos(), reactiveRanges) || inRanges(expr.Pos(), clipboardRanges) {
			return true
		}
		*failures = append(*failures, fset.Position(expr.Pos()).String()+": translated string concatenated outside a locale-reading binding")
		return true
	})
}

func scanFile(t *testing.T, path string, failures *[]string) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	scanCompositeLiterals(file, fset, failures)
	scanFrozenTranslatedConcatenations(file, fset, failures)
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
		if textNodeCall(fnName) {
			for _, arg := range call.Args[:min(2, len(call.Args))] {
				for _, lit := range stringLiterals(arg) {
					value := strings.Trim(lit.Value, "`\"")
					if literalAllowlist[value] || !englishWord.MatchString(value) {
						continue
					}
					pos := fset.Position(lit.Pos())
					*failures = append(*failures, pos.String()+": "+value)
				}
			}
			return true
		}
		return true
	})
}

func TestPlainTranslatedStringsRelocalizeInPlace(t *testing.T) {
	mygo.App.SetLanguages("en", "zh-CN")
	t.Cleanup(func() { mygo.App.SetLanguages() })

	translator, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	tester := ui.NewTester(func() {
		ui.Text(translator.T("common.confirm"))
		ui.Button("").Label(translator.T("common.cancel")).Tooltip(translator.T("common.confirm"))
	}, 300, 200)
	t.Cleanup(func() {
		tester.SetLocale("")
		tester.Close()
	})
	tester.Frame()

	accessName := func() string {
		for _, node := range tester.AccessAll() {
			if node.Role == ui.RoleButton {
				return node.Name
			}
		}
		return ""
	}
	if !tester.HasExactText("Confirm") || accessName() != "Cancel" {
		t.Fatalf("initial English UI missing; texts=%v access=%v", tester.Texts(), tester.AccessAll())
	}
	if !translator.SetLocale("zh-CN") {
		t.Fatal("zh-CN catalog missing")
	}
	tester.SetLocale("zh-CN")
	tester.Frame()
	if !tester.HasExactText("确认") || accessName() != "取消" {
		t.Fatalf("plain translated strings did not relocalize in place; texts=%v access=%v", tester.Texts(), tester.AccessAll())
	}
}
