package hostinfo

import (
	"syscall"
	"unsafe"
)

// MEMORYSTATUSEX (API Windows GlobalMemoryStatusEx)
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func totalMemoryMB() int64 { return int64(memStatus().TotalPhys >> 20) }

// availMemoryMB : mémoire physique disponible.
func availMemoryMB() int64 { return int64(memStatus().AvailPhys >> 20) }

func memStatus() memoryStatusEx {
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(&m))); r == 0 {
		return memoryStatusEx{}
	}
	return m
}
