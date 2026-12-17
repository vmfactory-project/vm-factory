package hostinfo

import (
	"syscall"
	"unsafe"
)

// DiskFree : octets libres pour l'utilisateur sur le disque qui contient path (-1 = inconnu).
func DiskFree(path string) int64 {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return -1
	}
	var free, total, all uint64
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&all))); r == 0 {
		return -1
	}
	return int64(free)
}
