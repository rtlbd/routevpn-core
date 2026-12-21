//go:build load && linux

package fleet_test

import "syscall"

// freeBytes returns the space available to unprivileged users on the file
// system that holds path.
func freeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}
