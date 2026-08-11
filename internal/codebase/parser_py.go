package codebase

import (
	"bufio"
	"os"
	"regexp"
	"strings"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

var (
	pyImportRegex = regexp.MustCompile(`^(?:from\s+([A-Za-z0-9_.]+)\s+import|import\s+([A-Za-z0-9_.]+))`)
	pyClassRegex  = regexp.MustCompile(`^class\s+([A-Za-z0-9_]+)(?:\(([^)]*)\))?:`)
	pyFuncRegex   = regexp.MustCompile(`^(?:\s*)(?:async\s+)?def\s+([A-Za-z0-9_]+)\s*\(([^)]*)\)(?:\s*->\s*[^:]+)?:`)
	pyCallRegex   = regexp.MustCompile(`\b([A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)*)\s*\(`)
)

// ParsePythonFile parses Python source files into structured domain metadata.
func ParsePythonFile(relPath, absPath string) (*domain.CodeFile, error) {
	file, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	codeFile := &domain.CodeFile{
		Path:     relPath,
		Language: "python",
	}

	scanner := bufio.NewScanner(file)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	codeFile.LOC = len(lines)

	var currentClass string

	for i, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		lineNum := i + 1

		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}

		// Imports
		if matches := pyImportRegex.FindStringSubmatch(line); len(matches) > 1 {
			imp := matches[1]
			if imp == "" && len(matches) > 2 {
				imp = matches[2]
			}
			if imp != "" {
				codeFile.Imports = append(codeFile.Imports, imp)
			}
			continue
		}

		// Class
		if m := pyClassRegex.FindStringSubmatch(line); len(m) > 1 {
			currentClass = m[1]
			doc := extractPythonDocstring(lines, i+1)
			codeFile.Symbols = append(codeFile.Symbols, domain.CodeSymbol{
				Name:      currentClass,
				Kind:      domain.SymbolKindStruct,
				Signature: line,
				Doc:       doc,
				File:      relPath,
				StartLine: lineNum,
				EndLine:   lineNum,
				Exported:  !strings.HasPrefix(currentClass, "_"),
			})
			continue
		}

		// Function or Method
		if m := pyFuncRegex.FindStringSubmatch(line); len(m) > 1 {
			name := m[1]
			isMethod := strings.HasPrefix(rawLine, "    ") || strings.HasPrefix(rawLine, "\t")
			kind := domain.SymbolKindFunction
			displayName := name
			receiver := ""

			if isMethod && currentClass != "" {
				kind = domain.SymbolKindMethod
				receiver = currentClass
				displayName = currentClass + "." + name
			} else if !isMethod {
				currentClass = "" // Reset class context for top-level functions
			}

			doc := extractPythonDocstring(lines, i+1)
			calls := extractPyCalls(lines, i)

			codeFile.Symbols = append(codeFile.Symbols, domain.CodeSymbol{
				Name:      displayName,
				Kind:      kind,
				Receiver:  receiver,
				Signature: line,
				Doc:       doc,
				File:      relPath,
				StartLine: lineNum,
				EndLine:   lineNum + len(calls),
				Exported:  !strings.HasPrefix(name, "_"),
				Calls:     calls,
			})
		}
	}

	return codeFile, nil
}

func extractPythonDocstring(lines []string, startIdx int) string {
	if startIdx >= len(lines) {
		return ""
	}
	first := strings.TrimSpace(lines[startIdx])
	if strings.HasPrefix(first, `"""`) || strings.HasPrefix(first, `'''`) {
		quote := first[:3]
		trimmed := strings.TrimPrefix(first, quote)
		if strings.HasSuffix(trimmed, quote) && len(trimmed) > 0 {
			return strings.TrimSuffix(trimmed, quote)
		}
		var doc []string
		doc = append(doc, trimmed)
		for j := startIdx + 1; j < len(lines); j++ {
			l := strings.TrimSpace(lines[j])
			if strings.HasSuffix(l, quote) {
				doc = append(doc, strings.TrimSuffix(l, quote))
				break
			}
			doc = append(doc, l)
		}
		return strings.TrimSpace(strings.Join(doc, "\n"))
	}
	return ""
}

func extractPyCalls(lines []string, startIdx int) []string {
	seen := make(map[string]bool)
	var calls []string
	limit := startIdx + 25
	if limit > len(lines) {
		limit = len(lines)
	}

	for i := startIdx + 1; i < limit; i++ {
		matches := pyCallRegex.FindAllStringSubmatch(lines[i], -1)
		for _, m := range matches {
			if len(m) > 1 {
				callee := m[1]
				if !isPyBuiltin(callee) && !seen[callee] {
					seen[callee] = true
					calls = append(calls, callee)
				}
			}
		}
	}
	return calls
}

func isPyBuiltin(name string) bool {
	switch name {
	case "if", "for", "while", "def", "class", "print", "len", "range", "str", "int", "float", "dict", "list", "set", "super", "isinstance":
		return true
	default:
		return false
	}
}
