//go:build !darwin && !linux && !windows

package sqlite

func validateLocalFilesystem(string) error {
	return nil
}
