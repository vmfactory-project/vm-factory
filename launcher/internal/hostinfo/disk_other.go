//go:build !linux && !darwin && !freebsd && !windows

package hostinfo

func DiskFree(string) int64 { return -1 }
