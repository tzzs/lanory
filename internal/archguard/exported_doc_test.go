package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestExportedSymbolsAreDocumented enforces the repository convention that
// every exported symbol carries a doc comment. It replaces the sentence that
// used to state this in docs/development.md.
func TestExportedSymbolsAreDocumented(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	var missing []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "dist", "web", ".worktrees":
				return filepath.SkipDir
			case "cmd":
				// package main cannot be imported, so its "exported" symbols
				// are not part of any API a caller can depend on.
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if perr != nil {
			return perr
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Name.IsExported() && decl.Doc == nil {
					missing = append(missing, rel+":"+decl.Name.Name)
				}
			case *ast.GenDecl:
				if decl.Tok == token.IMPORT {
					continue
				}
				for _, spec := range decl.Specs {
					name, doc := specNameAndDoc(spec)
					if name == "" || !ast.IsExported(name) {
						continue
					}
					if decl.Doc == nil && doc == nil {
						// A doc comment on a const/var block covers every spec in
						// that block. Individual constants inside an enumeration
						// are self-explanatory and do not need another comment.
						if decl.Lparen.IsValid() {
							continue
						}
						missing = append(missing, rel+":"+name)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(missing) > 0 {
		t.Errorf("%d exported symbol(s) without a doc comment:", len(missing))
		for _, m := range missing {
			t.Errorf("  %s", m)
		}
	}
}

func specNameAndDoc(spec ast.Spec) (string, *ast.CommentGroup) {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return s.Name.Name, s.Doc
	case *ast.ValueSpec:
		if len(s.Names) == 0 {
			return "", nil
		}
		return s.Names[0].Name, s.Doc
	}
	return "", nil
}
