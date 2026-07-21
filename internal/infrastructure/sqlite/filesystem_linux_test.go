//go:build linux

package sqlite

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestRemoteLinuxFilesystemTypes(t *testing.T) {
	for _, filesystemType := range []int64{
		unix.AFS_SUPER_MAGIC,
		unix.CEPH_SUPER_MAGIC,
		unix.CODA_SUPER_MAGIC,
		unix.NFS_SUPER_MAGIC,
		unix.SMB_SUPER_MAGIC,
		unix.SMB2_SUPER_MAGIC,
	} {
		if !remoteLinuxFilesystem(filesystemType) {
			t.Fatalf("filesystem type %#x was not classified as remote", filesystemType)
		}
	}
}
