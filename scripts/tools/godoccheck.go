// godoccheck reports exported Go symbols that have no doc comment, with a per-file baseline so the
// gate can be introduced on a 28k-line codebase without blocking every existing file.
//
// Go's documentation tooling (go doc, pkgsite) renders whatever comments exist; there is no
// enforcement. This tool is that enforcement: an exported symbol added to a file must carry a doc
// comment, otherwise the baseline count for that file rises and the check fails. Removing a symbol
// lowers the count and is always allowed.
//
// Usage, from the repository root:
//
//	go run scripts/tools/godoccheck.go -dir platform -baseline scripts/tools/go-doc-baseline.json -check
//	go run scripts/tools/godoccheck.go -dir platform -baseline scripts/tools/go-doc-baseline.json -update
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type baseline map[string]int

// missingSymbol is one undocumented exported declaration.
type missingSymbol struct {
	File   string
	Symbol string
	Line   int
}

func main() {
	dir := flag.String("dir", "platform", "directory of Go files to scan")
	baselinePath := flag.String("baseline", "scripts/tools/go-doc-baseline.json", "baseline file path")
	update := flag.Bool("update", false, "rewrite the baseline from the current tree")
	check := flag.Bool("check", false, "fail when a file has more undocumented symbols than its baseline")
	flag.Parse()

	missing, err := scan(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "godoccheck: %v\n", err)
		os.Exit(2)
	}

	counts := baseline{}
	for _, m := range missing {
		counts[m.File]++
	}

	if *update {
		writeBaseline(*baselinePath, counts)
		fmt.Printf("godoccheck: baseline written to %v (%v files, %v undocumented symbols)\n",
			*baselinePath, len(counts), len(missing))
		return
	}

	if !*check {
		for _, m := range missing {
			fmt.Printf("%v:%v %v\n", m.File, m.Line, m.Symbol)
		}
		fmt.Printf("godoccheck: %v undocumented exported symbols\n", len(missing))
		return
	}

	old := readBaseline(*baselinePath)
	regressions := []string{}
	for file, n := range counts {
		if n > old[file] {
			regressions = append(regressions, file)
		}
	}
	sort.Strings(regressions)

	if len(regressions) == 0 {
		fmt.Printf("godoccheck: ok (%v undocumented symbols, none new)\n", len(missing))
		return
	}

	for _, file := range regressions {
		fmt.Fprintf(os.Stderr, "%v: %v undocumented exported symbol(s), baseline %v\n", file, counts[file], old[file])
		for _, m := range missing {
			if m.File == file {
				fmt.Fprintf(os.Stderr, "  %v:%v %v\n", m.File, m.Line, m.Symbol)
			}
		}
	}
	fmt.Fprintln(os.Stderr, "\nAdd a doc comment starting with the symbol name, or run:")
	fmt.Fprintln(os.Stderr, "  go run scripts/tools/godoccheck.go -dir platform -baseline scripts/tools/go-doc-baseline.json -update")
	fmt.Fprintln(os.Stderr, "The baseline may only be raised for a conscious decision (e.g. a generated file).")
	os.Exit(1)
}

// scan parses every Go file in dir and returns the exported declarations without a doc comment.
func scan(dir string) ([]missingSymbol, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)

	fset := token.NewFileSet()
	out := []missingSymbol{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, file, nil, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %v: %w", file, err)
		}
		name := filepath.ToSlash(file)
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				// Methods are documented too: go doc groups them under the type.
				if !ast.IsExported(d.Name.Name) {
					continue
				}
				if d.Doc != nil && len(d.Doc.List) > 0 {
					continue
				}
				out = append(out, missingSymbol{File: name, Symbol: d.Name.Name, Line: fset.Position(d.Pos()).Line})
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				if d.Doc != nil && len(d.Doc.List) > 0 {
					// A documented group documents every spec inside it.
					continue
				}
				for _, spec := range d.Specs {
					for _, ident := range specNames(spec) {
						if !ast.IsExported(ident) {
							continue
						}
						out = append(out, missingSymbol{File: name, Symbol: ident, Line: fset.Position(spec.Pos()).Line})
					}
				}
			}
		}
	}
	return out, nil
}

// specNames returns the declared names of a type/var/const spec.
func specNames(spec ast.Spec) []string {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return []string{s.Name.Name}
	case *ast.ValueSpec:
		names := make([]string, 0, len(s.Names))
		for _, n := range s.Names {
			names = append(names, n.Name)
		}
		return names
	}
	return nil
}

func readBaseline(path string) baseline {
	b, err := os.ReadFile(path)
	if err != nil {
		return baseline{}
	}
	var out baseline
	if json.Unmarshal(b, &out) != nil {
		return baseline{}
	}
	return out
}

func writeBaseline(path string, counts baseline) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		fmt.Fprintf(os.Stderr, "godoccheck: %v\n", err)
		os.Exit(2)
	}
	b, _ := json.MarshalIndent(counts, "", "  ")
	b = append(b, '\n')
	if err := os.WriteFile(path, b, 0644); err != nil {
		fmt.Fprintf(os.Stderr, "godoccheck: %v\n", err)
		os.Exit(2)
	}
}
