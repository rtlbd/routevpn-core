//go:build linux

package sysinfo

import (
	"errors"
	"os"
	"syscall"
)

// supported is true where the host can be sampled (/proc, uname, statfs).
const supported = true

// uname returns the kernel release and machine (uname -r, uname -m).
func uname() (release, machine string, err error) {
	var u syscall.Utsname
	if err := syscall.Uname(&u); err != nil {
		return "", "", err
	}
	return utsString(u.Release[:]), utsString(u.Machine[:]), nil
}

// utsString converts a NUL-terminated utsname field (int8 or uint8,
// depending on the architecture) to a string.
func utsString[T int8 | uint8](f []T) string {
	b := make([]byte, 0, len(f))
	for _, c := range f {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return string(b)
}

// diskUsage measures the filesystem that holds path: used and total bytes
// as df counts them (used = total - free). ok is false when path does not
// exist.
func diskUsage(path string) (used, total int64, ok bool, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, false, nil
		}
		return 0, 0, false, err
	}
	bsize := uint64(st.Bsize) //nolint:gosec // the block size is positive
	if bsize == 0 || st.Blocks == 0 || st.Blocks > (1<<62)/bsize || st.Bfree > st.Blocks {
		return 0, 0, false, nil
	}
	total = int64(st.Blocks * bsize)             //nolint:gosec // bounded above
	used = int64((st.Blocks - st.Bfree) * bsize) //nolint:gosec // bounded above
	return used, total, true, nil
}
