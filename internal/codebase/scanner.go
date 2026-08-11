package codebase

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var defaultIgnoreFolders = map[string]bool{
	".git":         true,
	".github":      true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"bin":          true,
	"target":       true,
	".next":        true,
	".turbo":       true,
	".cache":       true,
	"tmp":          true,
}

var supportedExtensions = map[string]string{
	".go":   "go",
	".ts":   "typescript",
	".tsx":  "typescript",
	".js":   "javascript",
	".jsx":  "javascript",
	".py":   "python",
	".rs":   "rust",
	".sql":  "sql",
	".json": "json",
	".yaml": "yaml",
	".yml":  "yaml",
	".md":   "markdown",
}

// ScannedFileInfo represents a discovered source file.
type ScannedFileInfo struct {
	RelativePath string
	AbsolutePath string
	Language     string
	Size         int64
	ModTime      time.Time
	Hash         string
}

// ScanDirectory walks the root directory and discovers indexable files.
func ScanDirectory(rootDir string, customIgnorePatterns []string) ([]ScannedFileInfo, error) {
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return nil, err
	}

	ignoreList := loadIgnorePatterns(absRoot, customIgnorePatterns)
	var files []ScannedFileInfo

	err = filepath.Walk(absRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}

		relPath, err := filepath.Rel(absRoot, path)
		if err != nil {
			return nil
		}
		relPath = filepath.ToSlash(relPath)

		if info.IsDir() {
			base := filepath.Base(path)
			if defaultIgnoreFolders[base] || isIgnored(relPath, true, ignoreList) {
				return filepath.SkipDir
			}
			return nil
		}

		if !info.Mode().IsRegular() || info.Size() > 5<<20 { // Skip files larger than 5 MB
			return nil
		}

		ext := strings.ToLower(filepath.Ext(path))
		lang, ok := supportedExtensions[ext]
		if !ok {
			return nil
		}

		if isIgnored(relPath, false, ignoreList) {
			return nil
		}

		hash, err := computeFileHash(path)
		if err != nil {
			return nil
		}

		files = append(files, ScannedFileInfo{
			RelativePath: relPath,
			AbsolutePath: path,
			Language:     lang,
			Size:         info.Size(),
			ModTime:      info.ModTime().UTC(),
			Hash:         hash,
		})
		return nil
	})

	return files, err
}

func computeFileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func loadIgnorePatterns(rootDir string, customPatterns []string) []string {
	var patterns []string
	patterns = append(patterns, customPatterns...)

	for _, ignoreFile := range []string{".gitignore", ".ogmignore"} {
		path := filepath.Join(rootDir, ignoreFile)
		if file, err := os.Open(path); err == nil {
			scanner := bufio.NewScanner(file)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line != "" && !strings.HasPrefix(line, "#") {
					patterns = append(patterns, filepath.ToSlash(line))
				}
			}
			file.Close()
		}
	}
	return patterns
}

func isIgnored(relPath string, isDir bool, patterns []string) bool {
	cleanRel := filepath.ToSlash(relPath)
	parts := strings.Split(cleanRel, "/")

	for _, part := range parts {
		if defaultIgnoreFolders[part] {
			return true
		}
	}

	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}

		pattern = strings.TrimPrefix(pattern, "/")
		trailingSlash := strings.HasSuffix(pattern, "/")
		pattern = strings.TrimSuffix(pattern, "/")

		if trailingSlash && !isDir {
			continue
		}

		if match, _ := filepath.Match(pattern, cleanRel); match {
			return true
		}
		if match, _ := filepath.Match(pattern, filepath.Base(cleanRel)); match {
			return true
		}
		if strings.HasPrefix(cleanRel, pattern+"/") || cleanRel == pattern {
			return true
		}
	}
	return false
}
