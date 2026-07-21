//go:build linux

package sqlite

import (
	"errors"

	"golang.org/x/sys/unix"
)

func validateLocalFilesystem(path string) error {
	var statistics unix.Statfs_t
	if err := unix.Statfs(path, &statistics); err != nil {
		return errors.New("database.path filesystem cannot be inspected")
	}
	if remoteLinuxFilesystem(int64(statistics.Type)) {
		return errors.New("database.path must use a local filesystem")
	}
	return nil
}

func remoteLinuxFilesystem(filesystemType int64) bool {
	switch filesystemType {
	case unix.AFS_SUPER_MAGIC,
		unix.CEPH_SUPER_MAGIC,
		unix.CODA_SUPER_MAGIC,
		unix.NFS_SUPER_MAGIC,
		unix.SMB_SUPER_MAGIC,
		unix.SMB2_SUPER_MAGIC:
		return true
	default:
		return false
	}
}
