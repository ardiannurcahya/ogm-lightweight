package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

type MaintenanceOptions struct {
	Operation    string
	Path         string
	ProjectID    string
	OwnerEmail   string
	OlderThan    time.Duration
	Apply        bool
	ResourceType string
	ResourceID   string
	Reason       string
	HoldID       string
}

func Maintenance(ctx context.Context, cfg config.Config, options MaintenanceOptions, output io.Writer, logger *slog.Logger) error {
	if options.Operation == "restore" || options.Operation == "vacuum" {
		if !options.Apply {
			return fmt.Errorf("%s requires -apply", options.Operation)
		}
	}
	shared := options.Operation == "backup" || options.Operation == "integrity" || options.Operation == "checkpoint" || options.Operation == "export"
	var operationLock *storesqlite.OperationLock
	var err error
	if shared {
		operationLock, err = storesqlite.AcquireSharedOperationLock(ctx, cfg.Database.Path)
	} else {
		operationLock, err = storesqlite.AcquireOperationLock(ctx, cfg.Database.Path)
	}
	if err != nil {
		return errors.New("database is in use by an active service or operation")
	}
	defer operationLock.Close()
	if options.Operation == "restore" {
		if err := storesqlite.Restore(ctx, cfg.Database.Path, options.Path, true); err != nil {
			return err
		}
		logger.Info("database restored", "operation", "database.restore", "result", "success")
		return nil
	}
	database, err := storesqlite.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.Initialize(ctx, false); err != nil {
		return err
	}
	switch options.Operation {
	case "backup":
		err = database.Backup(ctx, options.Path)
	case "integrity":
		err = database.IntegrityCheck(ctx)
	case "checkpoint":
		err = database.Checkpoint(ctx)
	case "fts-rebuild":
		err = database.RebuildAllSearch(ctx)
	case "vacuum":
		err = database.Vacuum(ctx)
	case "export":
		var archive storesqlite.ProjectExport
		archive, err = database.ExportProject(ctx, options.ProjectID)
		if err == nil {
			var data []byte
			data, err = storesqlite.EncodeProjectExport(archive)
			if err == nil {
				err = storesqlite.AtomicWriteFile(cfg.Database.Path, options.Path, append(data, '\n'))
			}
		}
	case "import":
		var data []byte
		var source *os.File
		source, err = storesqlite.OpenRegularNoFollow(options.Path)
		if err == nil {
			data, err = io.ReadAll(io.LimitReader(source, 64<<20))
			closeErr := source.Close()
			if err == nil {
				err = closeErr
			}
		}
		if err == nil {
			var archive storesqlite.ProjectExport
			archive, err = storesqlite.DecodeProjectExport(data)
			if err == nil {
				err = database.ImportProject(ctx, archive, options.ProjectID, options.OwnerEmail, !options.Apply)
			}
		}
	case "retention":
		if options.OlderThan <= 0 {
			return errors.New("older-than must be greater than zero")
		}
		var result storesqlite.RetentionResult
		result, err = database.ApplyRetention(ctx, time.Now().UTC().Add(-options.OlderThan), !options.Apply)
		if err == nil {
			err = json.NewEncoder(output).Encode(result)
		}
	case "hold-create", "hold-list", "hold-release":
		var actorID string
		actorID, err = database.LegalHoldActor(ctx, options.ProjectID, options.OwnerEmail)
		if err == nil {
			switch options.Operation {
			case "hold-create":
				var hold storesqlite.LegalHold
				hold, err = database.CreateLegalHold(ctx, options.ProjectID, options.ResourceType, options.ResourceID, options.Reason, actorID)
				if err == nil {
					err = json.NewEncoder(output).Encode(hold)
				}
			case "hold-list":
				var holds []storesqlite.LegalHold
				holds, err = database.ListLegalHolds(ctx, options.ProjectID)
				if err == nil {
					err = json.NewEncoder(output).Encode(holds)
				}
			case "hold-release":
				err = database.ReleaseLegalHold(ctx, options.ProjectID, options.HoldID, actorID)
			}
		}
	default:
		return errors.New("unsupported maintenance operation")
	}
	if err != nil {
		return err
	}
	logger.Info("maintenance completed", "operation", "database."+options.Operation, "apply", options.Apply, "result", "success")
	return nil
}
