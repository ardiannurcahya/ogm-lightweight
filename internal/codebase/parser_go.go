package codebase

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"strings"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

// ParseGoFile parses a single Go source file into structured CodeFile domain metadata.
func ParseGoFile(relPath, absPath string) (*domain.CodeFile, error) {
	content, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	fileAST, err := parser.ParseFile(fset, absPath, content, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	codeFile := &domain.CodeFile{
		Path:     relPath,
		Language: "go",
		LOC:      fset.File(fileAST.Pos()).LineCount(),
		Package:  fileAST.Name.Name,
	}

	for _, imp := range fileAST.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		codeFile.Imports = append(codeFile.Imports, path)
	}

	ast.Inspect(fileAST, func(n ast.Node) bool {
		switch decl := n.(type) {
		case *ast.GenDecl:
			extractGenDecl(fset, decl, codeFile, relPath)
		case *ast.FuncDecl:
			extractFuncDecl(fset, decl, codeFile, relPath)
		}
		return true
	})

	return codeFile, nil
}

func extractGenDecl(fset *token.FileSet, decl *ast.GenDecl, file *domain.CodeFile, relPath string) {
	doc := strings.TrimSpace(decl.Doc.Text())

	for _, spec := range decl.Specs {
		typeSpec, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}

		symbolName := typeSpec.Name.Name
		startLine := fset.Position(typeSpec.Pos()).Line
		endLine := fset.Position(typeSpec.End()).Line
		specDoc := strings.TrimSpace(typeSpec.Doc.Text())
		if specDoc != "" {
			doc = specDoc
		}

		kind := domain.SymbolKindType
		var sig string

		switch t := typeSpec.Type.(type) {
		case *ast.StructType:
			kind = domain.SymbolKindStruct
			sig = "type " + symbolName + " struct"
		case *ast.InterfaceType:
			kind = domain.SymbolKindInterface
			sig = "type " + symbolName + " interface"
		default:
			_ = t
			sig = "type " + symbolName + " " + nodeToString(fset, typeSpec.Type)
		}

		file.Symbols = append(file.Symbols, domain.CodeSymbol{
			Name:      symbolName,
			Kind:      kind,
			Package:   file.Package,
			Signature: sig,
			Doc:       doc,
			File:      relPath,
			StartLine: startLine,
			EndLine:   endLine,
			Exported:  ast.IsExported(symbolName),
		})
	}
}

func extractFuncDecl(fset *token.FileSet, fn *ast.FuncDecl, file *domain.CodeFile, relPath string) {
	fnName := fn.Name.Name
	startLine := fset.Position(fn.Pos()).Line
	endLine := fset.Position(fn.End()).Line
	doc := strings.TrimSpace(fn.Doc.Text())

	kind := domain.SymbolKindFunction
	receiverName := ""

	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		kind = domain.SymbolKindMethod
		receiverName = nodeToString(fset, fn.Recv.List[0].Type)
	}

	sig := buildFuncSignature(fset, fn, receiverName)
	calls := extractCallsFromFunc(fn)

	file.Symbols = append(file.Symbols, domain.CodeSymbol{
		Name:      fnName,
		Kind:      kind,
		Package:   file.Package,
		Receiver:  receiverName,
		Signature: sig,
		Doc:       doc,
		File:      relPath,
		StartLine: startLine,
		EndLine:   endLine,
		Exported:  ast.IsExported(fnName),
		Calls:     calls,
	})
}

func buildFuncSignature(fset *token.FileSet, fn *ast.FuncDecl, receiver string) string {
	var buf strings.Builder
	buf.WriteString("func ")

	if receiver != "" {
		buf.WriteString("(")
		if len(fn.Recv.List) > 0 && len(fn.Recv.List[0].Names) > 0 {
			buf.WriteString(fn.Recv.List[0].Names[0].Name)
			buf.WriteString(" ")
		}
		buf.WriteString(receiver)
		buf.WriteString(") ")
	}

	buf.WriteString(fn.Name.Name)
	buf.WriteString("(")

	if fn.Type.Params != nil {
		for i, field := range fn.Type.Params.List {
			if i > 0 {
				buf.WriteString(", ")
			}
			names := make([]string, len(field.Names))
			for j, n := range field.Names {
				names[j] = n.Name
			}
			if len(names) > 0 {
				buf.WriteString(strings.Join(names, ", "))
				buf.WriteString(" ")
			}
			buf.WriteString(nodeToString(fset, field.Type))
		}
	}
	buf.WriteString(")")

	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
		buf.WriteString(" ")
		if len(fn.Type.Results.List) == 1 && len(fn.Type.Results.List[0].Names) == 0 {
			buf.WriteString(nodeToString(fset, fn.Type.Results.List[0].Type))
		} else {
			buf.WriteString("(")
			for i, field := range fn.Type.Results.List {
				if i > 0 {
					buf.WriteString(", ")
				}
				if len(field.Names) > 0 {
					buf.WriteString(field.Names[0].Name)
					buf.WriteString(" ")
				}
				buf.WriteString(nodeToString(fset, field.Type))
			}
			buf.WriteString(")")
		}
	}

	return buf.String()
}

func extractCallsFromFunc(fn *ast.FuncDecl) []string {
	if fn.Body == nil {
		return nil
	}

	seen := make(map[string]bool)
	var calls []string

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		callee := callTargetString(call.Fun)
		if callee != "" && !seen[callee] && !isBuiltin(callee) {
			seen[callee] = true
			calls = append(calls, callee)
		}
		return true
	})

	return calls
}

func callTargetString(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		x := callTargetString(e.X)
		if x != "" {
			return x + "." + e.Sel.Name
		}
		return e.Sel.Name
	default:
		return ""
	}
}

func nodeToString(fset *token.FileSet, node ast.Node) string {
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, node); err != nil {
		return ""
	}
	return buf.String()
}

func isBuiltin(name string) bool {
	switch name {
	case "append", "cap", "close", "complex", "copy", "delete", "imag", "len",
		"make", "new", "panic", "print", "println", "real", "recover", "min", "max", "clear":
		return true
	default:
		return false
	}
}
