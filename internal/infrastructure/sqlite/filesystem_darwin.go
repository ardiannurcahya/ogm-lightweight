//go:build darwin

package sqlite

import (
	"errors"
	"strings"

	"golang.org/x/sys/unix"
)

func validateLocalFilesystem(path string) error {
	var statistics unix.Statfs_t
	if err := unix.Statfs(path, &statistics); err != nil {
		return errors.New("database.path filesystem cannot be inspected")
	}
	filesystemName := byteString(statistics.Fstypename[:])
	switch strings.ToLower(filesystemName) {
	case "afpfs", "nfs", "smbfs", "webdav":
		return errors.New("database.path must use a local filesystem")
	default:
		return nil
	}
}

func byteString(value []byte) string {
	result := make([]byte, 0, len(value))
	for _, character := range value {
		if character == 0 {
			break
		}
		result = append(result, character)
	}
	return string(result)
}
