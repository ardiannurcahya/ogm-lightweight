//go:build !windows

package sqlite

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func tryAdvisoryLock(file *os.File, exclusive bool) error {
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	return unix.Flock(int(file.Fd()), mode|unix.LOCK_NB)
}
func openOperationLockFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG {
		file.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("operation lock is not a regular file")
	}
	return file, nil
}
func unlockAdvisory(file *os.File) error        { return unix.Flock(int(file.Fd()), unix.LOCK_UN) }
func downgradeAdvisoryLock(file *os.File) error { return unix.Flock(int(file.Fd()), unix.LOCK_SH) }
func isAdvisoryLockBusy(err error) bool {
	return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN)
}
