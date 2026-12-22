//go:build !linux && !windows

package hostinfo

func totalMemoryMB() int64 { return 0 }

func availMemoryMB() int64 { return 0 }
