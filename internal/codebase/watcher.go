package codebase

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
)

// WatcherConfig controls auto-sync behavior.
type WatcherConfig struct {
	Enabled        bool
	RootDir        string
	ProjectID      string
	DebouncePeriod time.Duration
	PollInterval   time.Duration
	IgnorePatterns []string
}

// Watcher manages background file synchronization and JIT freshness checks.
type Watcher struct {
	service   *Service
	config    WatcherConfig
	logger    *slog.Logger
	actor     application.Principal
	mu        sync.Mutex
	lastSync  time.Time
	fileState map[string]string // relPath -> hash
	cancel    context.CancelFunc
	done      chan struct{}
}

// NewWatcher creates a new auto-sync watcher instance.
func NewWatcher(service *Service, cfg WatcherConfig, actor application.Principal, logger *slog.Logger) *Watcher {
	if cfg.DebouncePeriod <= 0 {
		cfg.DebouncePeriod = 400 * time.Millisecond
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 2 * time.Second
	}
	if cfg.RootDir == "" {
		cfg.RootDir = "."
	}
	if cfg.ProjectID == "" {
		cfg.ProjectID = "default"
	}
	if logger == nil {
		logger = slog.Default()
	}

	return &Watcher{
		service:   service,
		config:    cfg,
		logger:    logger,
		actor:     actor,
		fileState: make(map[string]string),
		done:      make(chan struct{}),
	}
}

// Start begins background file change monitoring.
func (w *Watcher) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.config.Enabled {
		return nil
	}

	// Initial sync
	stats, err := w.service.IndexDirectory(ctx, w.actor, w.config.ProjectID, w.config.RootDir, w.config.IgnorePatterns)
	if err != nil {
		w.logger.Warn("initial codebase index failed", "error", err)
	} else {
		w.lastSync = time.Now()
		w.logger.Info("codebase indexed", "files", stats.FilesIndexed, "symbols", stats.SymbolsCount, "duration", stats.Duration)
	}

	watchCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel

	go w.watchLoop(watchCtx)
	return nil
}

// Stop stops the background watcher.
func (w *Watcher) Stop() {
	w.mu.Lock()
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	w.mu.Unlock()
	<-w.done
}

// CheckAndSyncJIT checks if files changed since last sync and updates immediately.
func (w *Watcher) CheckAndSyncJIT(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.config.Enabled {
		return nil
	}

	hasChanges := w.detectFileModifications()
	if !hasChanges {
		return nil
	}

	stats, err := w.service.IndexDirectory(ctx, w.actor, w.config.ProjectID, w.config.RootDir, w.config.IgnorePatterns)
	if err == nil {
		w.lastSync = time.Now()
		w.logger.Debug("JIT codebase auto-sync completed", "files", stats.FilesIndexed, "symbols", stats.SymbolsCount)
	}
	return err
}

func (w *Watcher) watchLoop(ctx context.Context) {
	defer close(w.done)
	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.mu.Lock()
			hasChanges := w.detectFileModifications()
			w.mu.Unlock()

			if hasChanges {
				time.Sleep(w.config.DebouncePeriod)
				w.mu.Lock()
				stats, err := w.service.IndexDirectory(ctx, w.actor, w.config.ProjectID, w.config.RootDir, w.config.IgnorePatterns)
				if err == nil {
					w.lastSync = time.Now()
					w.logger.Info("codebase auto-sync updated", "files", stats.FilesIndexed, "symbols", stats.SymbolsCount)
				}
				w.mu.Unlock()
			}
		}
	}
}

func (w *Watcher) detectFileModifications() bool {
	scanned, err := ScanDirectory(w.config.RootDir, w.config.IgnorePatterns)
	if err != nil {
		return false
	}

	if len(scanned) != len(w.fileState) {
		w.updateStateMap(scanned)
		return true
	}

	for _, file := range scanned {
		oldHash, exists := w.fileState[file.RelativePath]
		if !exists || oldHash != file.Hash {
			w.updateStateMap(scanned)
			return true
		}
	}

	return false
}

func (w *Watcher) updateStateMap(files []ScannedFileInfo) {
	newState := make(map[string]string, len(files))
	for _, f := range files {
		newState[f.RelativePath] = f.Hash
	}
	w.fileState = newState
}

// IsFileNewer returns true if a file on disk has a mod time newer than reference.
func IsFileNewer(path string, ref time.Time) bool {
	info, err := os.Stat(filepath.Clean(path))
	if err != nil {
		return false
	}
	return info.ModTime().After(ref)
}
