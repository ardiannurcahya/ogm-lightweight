package codebase

import (
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

// ParseSourceFile inspects the file based on language and extracts symbols.
func ParseSourceFile(relPath, absPath, language string) (*domain.CodeFile, error) {
	switch language {
	case "go":
		return ParseGoFile(relPath, absPath)
	case "typescript", "javascript":
		return ParseTSFile(relPath, absPath)
	case "python":
		return ParsePythonFile(relPath, absPath)
	default:
		return &domain.CodeFile{
			Path:     relPath,
			Language: language,
		}, nil
	}
}
