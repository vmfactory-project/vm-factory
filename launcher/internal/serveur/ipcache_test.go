package serveur

import (
	"testing"
	"time"

	"vmfactory/launcher/internal/pve"
)

// TestPoolIPsStopped : l'adresse d'une VM éteinte est oubliée ; rallumée, son adresse n'est affichée qu'une fois
// confirmée par l'agent invité (et non reprise de la mémoire).
func TestPoolIPsStopped(t *testing.T) {
	const key = "arret/8006"
	ipCacheMu.Lock()
	ipCache[key] = ipEntry{[]string{"10.10.10.15"}, time.Now(), ""}
	ipCacheMu.Unlock()
	defer dropIPs("arret", 8006)
	s := &Server{}
	if got := s.poolIPs("arret", nil, []pve.Guest{{VMID: 8006, Status: "running"}}, nil); len(got[8006]) != 1 {
		t.Fatalf("VM allumée : %v", got)
	}
	s.poolIPs("arret", nil, []pve.Guest{{VMID: 8006, Status: "stopped"}}, nil)
	ipCacheMu.Lock()
	_, still := ipCache[key]
	ipCacheMu.Unlock()
	if still {
		t.Fatal("adresse d'une VM éteinte gardée : elle s'afficherait dès le redémarrage, avant que la VM ne l'ait")
	}
}
