package redact

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var forbiddenMaskIdentifiers = map[string]struct{}{
	"maskedPassword":          {},
	"maskedSecretPlaceholder": {},
	"Mask":                    {},
}

func findBareReplaceAllRedactions(filename string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	var findings []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 3 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel == nil || sel.Sel.Name != "ReplaceAll" {
			return true
		}
		pkgIdent, ok := sel.X.(*ast.Ident)
		if !ok || pkgIdent.Name != "strings" {
			return true
		}
		if isMaskExpr(call.Args[2]) {
			pos := fset.Position(call.Pos())
			findings = append(findings, pos.String()+": use internal/redact instead of bare strings.ReplaceAll(..., mask)")
		}
		return true
	})
	return findings, nil
}

func isMaskExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			unquoted, err := strconv.Unquote(e.Value)
			return err == nil && unquoted == Mask
		}
	case *ast.Ident:
		_, hit := forbiddenMaskIdentifiers[e.Name]
		return hit
	case *ast.SelectorExpr:
		if e.Sel != nil && e.Sel.Name == "Mask" {
			return true
		}
	}
	return false
}

func TestNoBareStringsReplaceAllRedaction(t *testing.T) {
	t.Parallel()
	repoRoot := filepath.Join("..", "..")
	var violations []string
	for _, root := range []string{"cmd", "internal"} {
		absRoot := filepath.Join(repoRoot, root)
		err := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			relSlash := filepath.ToSlash(rel)
			if strings.HasPrefix(relSlash, "internal/redact/") {
				return nil
			}
			found, parseErr := findBareReplaceAllRedactions(path, nil)
			if parseErr != nil {
				return parseErr
			}
			for _, f := range found {
				violations = append(violations, strings.Replace(f, path, relSlash, 1))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("found bare strings.ReplaceAll redaction outside internal/redact:\n  %s", strings.Join(violations, "\n  "))
	}
}

func TestGuardDetectsBareRedactionAndAllowsNonSecretReplaceAll(t *testing.T) {
	t.Parallel()
	bad := `package foo
import "strings"
func f(s, secret string) string {
	s = strings.ReplaceAll(s, secret, "***")
	return strings.ReplaceAll(s, secret, maskedPassword)
}
`
	found, err := findBareReplaceAllRedactions("bad.go", bad)
	if err != nil {
		t.Fatalf("parse bad: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("got %d findings, want 2: %v", len(found), found)
	}

	good := `package foo
import "strings"
func f(path, text string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	return strings.ReplaceAll(text, "placeholder", "\"***\"")
}
`
	found, err = findBareReplaceAllRedactions("good.go", good)
	if err != nil {
		t.Fatalf("parse good: %v", err)
	}
	if len(found) != 0 {
		t.Fatalf("unexpected findings for benign ReplaceAll: %v", found)
	}
}
