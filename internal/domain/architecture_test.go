package domain

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDomainDoesNotImportAdapters(t *testing.T) {
	forbidden := []string{
		"database/sql",
		"net/http",
		"internal/transport",
		"internal/infrastructure",
		"modernc.org/sqlite",
		"mattn/go-sqlite3",
		"openai",
	}
	var files []string
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(): %v", err)
	}
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%q): %v", file, err)
		}
		for _, imported := range parsed.Imports {
			path, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatalf("Unquote(%q): %v", imported.Path.Value, err)
			}
			for _, denied := range forbidden {
				if path == denied || strings.Contains(path, denied) {
					t.Errorf("domain file %s imports forbidden adapter package %s", file, path)
				}
			}
		}
	}
}
