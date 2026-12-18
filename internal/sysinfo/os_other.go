//go:build !linux

package sysinfo

import "errors"

// supported is false: the host is sampled on Linux only (the Core's
// containers); elsewhere the sampler does nothing.
const supported = false

func uname() (release, machine string, err error) { return "", "", errors.ErrUnsupported }

func diskUsage(string) (used, total int64, ok bool, err error) { return 0, 0, false, nil }
