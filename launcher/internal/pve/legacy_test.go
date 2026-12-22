package pve

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLegacyPfSense : un fichier écrit par la 2i.6 (pfSense unique) est relu et converti.
func TestLegacyPfSense(t *testing.T) {
	f := filepath.Join(t.TempDir(), "s.toml")
	_ = os.WriteFile(f, []byte(`nom = "x"
url = "https://192.0.2.10:8006"
node = "pve"
pool = "vmfactory"
wan_bridge = "vmbr0"
iso_storage = "local"
vmid_min = 8000
vmid_max = 8999
token_id = "vmfactory@pve!demo"
token_secret = "00000000-0000-0000-0000-000000000000"
pfsense_vm = 8003
pfsense_reseaux = "lan_server,lan_client"
pfsense_dhcp = "lan_client:10.10.20.100-10.10.20.199"

[reseaux]
lan_server = "lab1"
lan_client = "lab2"
`), 0o600)
	c, err := LoadConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := c.PfSenses[8003]
	if !ok || p.WAN != "vmbr0" || len(p.Ifaces) != 2 || p.Ifaces[1].Bridge != "lab2" || p.Ifaces[1].DHCP == "" || p.Ifaces[0].IP != "10.10.10.1" {
		t.Fatalf("conversion : %+v", c.PfSenses)
	}
	if err := WriteConfig(f, c); err != nil {
		t.Fatal(err)
	}
	if c2, err := LoadConfig(f); err != nil || c2.PfSenses[8003].String() != p.String() {
		t.Fatalf("relecture : %v %+v", err, c2.PfSenses)
	}
}
