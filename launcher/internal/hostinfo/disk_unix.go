//go:build linux || darwin || freebsd

package hostinfo

import "syscall"

// DiskFree : octets libres pour l'utilisateur sur le disque qui contient path (-1 = inconnu).
func DiskFree(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
