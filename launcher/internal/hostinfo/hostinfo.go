// Package hostinfo donne les capacités du PC (processeurs, mémoire) pour guider l'utilisateur
// (« votre PC : 8 cœurs, 16 Go ») et éviter de demander plus de ressources qu'il n'en a.
package hostinfo

import "runtime"

type Info struct {
	CPUs     int   `json:"cpus"`
	MemoryMB int64 `json:"memory_mb"` // 0 si inconnue
	AvailMB  int64 `json:"avail_mb"`  // mémoire disponible maintenant (0 si inconnue)
}

func Get() Info {
	return Info{CPUs: runtime.NumCPU(), MemoryMB: totalMemoryMB(), AvailMB: availMemoryMB()}
}

// AvailMemoryMB : mémoire disponible maintenant (0 si inconnue).
func AvailMemoryMB() int64 { return availMemoryMB() }
