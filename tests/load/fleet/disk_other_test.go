//go:build load && !linux

package fleet_test

import "errors"

// freeBytes is only implemented on Linux; FLEET_LOAD_WATCH_PATH is refused
// elsewhere.
func freeBytes(string) (uint64, error) {
	return 0, errors.New("FLEET_LOAD_WATCH_PATH needs Linux")
}
