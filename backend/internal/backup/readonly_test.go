package backup

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestBackupDoesNotUseTheWriteSession pins the structure that keeps backups
// read-only: the write API of imapx is only reachable through
// imapx.WriteSession, and no non-test file of this package may name it.
func TestBackupDoesNotUseTheWriteSession(t *testing.T) {
	forbidden := map[string]bool{"ConnectWrite": true, "WriteSession": true, "CopyTo": true, "MoveTo": true}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources found: %v", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if forbidden[n.Sel.Name] {
					t.Errorf("%s: %s uses %s", name, fset.Position(n.Pos()), n.Sel.Name)
				}
			case *ast.Ident:
				if n.Name == "ConnectWrite" || n.Name == "WriteSession" {
					t.Errorf("%s: %s names %s", name, fset.Position(n.Pos()), n.Name)
				}
			}
			return true
		})
	}
}
