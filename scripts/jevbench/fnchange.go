//go:build ignore

// fnchange prints, as JSON, the single function whose body differs between two
// versions of a Go file, or exits 1 when zero or several functions changed.
package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
)

type fn struct{ name, src string }

func funcs(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, data, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		name := fd.Name.Name
		if fd.Recv != nil && len(fd.Recv.List) > 0 {
			t := fd.Recv.List[0].Type
			if s, ok := t.(*ast.StarExpr); ok {
				t = s.X
			}
			if id, ok := t.(*ast.Ident); ok {
				name = id.Name + "." + name
			} else if ix, ok := t.(*ast.IndexExpr); ok {
				if id, ok := ix.X.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
		}
		start := fd.Pos()
		if fd.Doc != nil {
			start = fd.Type.Pos()
		}
		out[name] = string(data[fset.Position(start).Offset:fset.Position(fd.End()).Offset])
	}
	return out, nil
}

func main() {
	before, err := funcs(os.Args[1])
	if err != nil {
		os.Exit(2)
	}
	after, err := funcs(os.Args[2])
	if err != nil {
		os.Exit(2)
	}
	var changed []string
	for name, src := range after {
		if b, ok := before[name]; ok && b != src {
			changed = append(changed, name)
		}
	}
	added := 0
	for name := range after {
		if _, ok := before[name]; !ok {
			added++
		}
	}
	if len(changed) != 1 || added > 0 {
		os.Exit(1)
	}
	n := changed[0]
	_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"function": n, "before": before[n], "after": after[n]})
}
