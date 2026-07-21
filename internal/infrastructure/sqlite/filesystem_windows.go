//go:build windows

package sqlite

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func validateLocalFilesystem(path string) error {
	volume := filepath.VolumeName(path)
	if volume == "" || len(volume) > 2 {
		return errors.New("database.path must use a local filesystem")
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return errors.New("database.path filesystem cannot be inspected")
	}
	switch windows.GetDriveType(root) {
	case windows.DRIVE_FIXED:
		return nil
	case windows.DRIVE_REMOTE:
		return errors.New("database.path must use a local filesystem")
	default:
		return errors.New("database.path must use a fixed local filesystem")
	}
}
