package codebase

import (
	"bufio"
	"os"
	"regexp"
	"strings"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

var (
	tsImportRegex    = regexp.MustCompile(`import\s+(?:(?:\{[^}]*\}|\*\s+as\s+\w+|\w+)\s+from\s+)?['"]([^'"]+)['"]`)
	tsClassRegex     = regexp.MustCompile(`^(?:export\s+)?(?:abstract\s+)?class\s+([A-Za-z0-9_$]+)`)
	tsInterfaceRegex = regexp.MustCompile(`^(?:export\s+)?interface\s+([A-Za-z0-9_$]+)`)
	tsTypeRegex      = regexp.MustCompile(`^(?:export\s+)?type\s+([A-Za-z0-9_$]+)\s*=`)
	tsFuncRegex      = regexp.MustCompile(`^(?:export\s+)?(?:async\s+)?function\s+([A-Za-z0-9_$]+)\s*\(([^)]*)\)`)
	tsArrowRegex     = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z0-9_$]+)\s*=\s*(?:async\s*)?\(([^)]*)\)\s*(?::\s*[^=]+)?\s*=>`)
	tsCallRegex      = regexp.MustCompile(`\b([A-Za-z0-9_$]+(?:\.[A-Za-z0-9_$]+)*)\s*\(`)
)

// ParseTSFile parses TypeScript or JavaScript source files into structured domain metadata.
func ParseTSFile(relPath, absPath string) (*domain.CodeFile, error) {
	file, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	codeFile := &domain.CodeFile{
		Path:     relPath,
		Language: "typescript",
	}
	if strings.HasSuffix(relPath, ".js") || strings.HasSuffix(relPath, ".jsx") {
		codeFile.Language = "javascript"
	}

	scanner := bufio.NewScanner(file)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	codeFile.LOC = len(lines)

	var currentDoc []string
	inBlockComment := false

	for i, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		lineNum := i + 1

		// Handle block comments (JSDoc)
		if strings.HasPrefix(line, "/**") {
			inBlockComment = true
			currentDoc = []string{strings.TrimPrefix(line, "/**")}
			if strings.HasSuffix(line, "*/") {
				inBlockComment = false
			}
			continue
		}
		if inBlockComment {
			if strings.HasSuffix(line, "*/") {
				inBlockComment = false
				currentDoc = append(currentDoc, strings.TrimSuffix(strings.TrimPrefix(line, "*"), "*/"))
			} else {
				currentDoc = append(currentDoc, strings.TrimPrefix(line, "*"))
			}
			continue
		}
		if strings.HasPrefix(line, "//") {
			currentDoc = append(currentDoc, strings.TrimPrefix(line, "//"))
			continue
		}

		// Imports
		if matches := tsImportRegex.FindStringSubmatch(line); len(matches) > 1 {
			codeFile.Imports = append(codeFile.Imports, matches[1])
			currentDoc = nil
			continue
		}

		docString := strings.TrimSpace(strings.Join(currentDoc, "\n"))

		// Class
		if m := tsClassRegex.FindStringSubmatch(line); len(m) > 1 {
			name := m[1]
			codeFile.Symbols = append(codeFile.Symbols, domain.CodeSymbol{
				Name:      name,
				Kind:      domain.SymbolKindStruct,
				Signature: line,
				Doc:       docString,
				File:      relPath,
				StartLine: lineNum,
				EndLine:   lineNum,
				Exported:  strings.HasPrefix(line, "export"),
			})
			currentDoc = nil
			continue
		}

		// Interface
		if m := tsInterfaceRegex.FindStringSubmatch(line); len(m) > 1 {
			name := m[1]
			codeFile.Symbols = append(codeFile.Symbols, domain.CodeSymbol{
				Name:      name,
				Kind:      domain.SymbolKindInterface,
				Signature: line,
				Doc:       docString,
				File:      relPath,
				StartLine: lineNum,
				EndLine:   lineNum,
				Exported:  strings.HasPrefix(line, "export"),
			})
			currentDoc = nil
			continue
		}

		// Type Alias
		if m := tsTypeRegex.FindStringSubmatch(line); len(m) > 1 {
			name := m[1]
			codeFile.Symbols = append(codeFile.Symbols, domain.CodeSymbol{
				Name:      name,
				Kind:      domain.SymbolKindType,
				Signature: line,
				Doc:       docString,
				File:      relPath,
				StartLine: lineNum,
				EndLine:   lineNum,
				Exported:  strings.HasPrefix(line, "export"),
			})
			currentDoc = nil
			continue
		}

		// Function Declaration
		if m := tsFuncRegex.FindStringSubmatch(line); len(m) > 1 {
			name := m[1]
			calls := extractTSCalls(lines, i)
			codeFile.Symbols = append(codeFile.Symbols, domain.CodeSymbol{
				Name:      name,
				Kind:      domain.SymbolKindFunction,
				Signature: line,
				Doc:       docString,
				File:      relPath,
				StartLine: lineNum,
				EndLine:   lineNum + len(calls),
				Exported:  strings.HasPrefix(line, "export"),
				Calls:     calls,
			})
			currentDoc = nil
			continue
		}

		// Arrow Function
		if m := tsArrowRegex.FindStringSubmatch(line); len(m) > 1 {
			name := m[1]
			calls := extractTSCalls(lines, i)
			codeFile.Symbols = append(codeFile.Symbols, domain.CodeSymbol{
				Name:      name,
				Kind:      domain.SymbolKindFunction,
				Signature: line,
				Doc:       docString,
				File:      relPath,
				StartLine: lineNum,
				EndLine:   lineNum + len(calls),
				Exported:  strings.HasPrefix(line, "export"),
				Calls:     calls,
			})
			currentDoc = nil
			continue
		}

		if line != "" && !strings.HasPrefix(line, "/*") {
			currentDoc = nil
		}
	}

	return codeFile, nil
}

func extractTSCalls(lines []string, startIdx int) []string {
	seen := make(map[string]bool)
	var calls []string
	limit := startIdx + 30
	if limit > len(lines) {
		limit = len(lines)
	}

	for i := startIdx + 1; i < limit; i++ {
		matches := tsCallRegex.FindAllStringSubmatch(lines[i], -1)
		for _, m := range matches {
			if len(m) > 1 {
				callee := m[1]
				if !isJSKeyword(callee) && !seen[callee] {
					seen[callee] = true
					calls = append(calls, callee)
				}
			}
		}
	}
	return calls
}

func isJSKeyword(name string) bool {
	switch name {
	case "if", "for", "while", "switch", "catch", "function", "return", "require", "console.log", "console.error":
		return true
	default:
		return false
	}
}
