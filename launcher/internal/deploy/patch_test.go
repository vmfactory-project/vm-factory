package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
)

func TestSetRelayOnExistingPfSense(t *testing.T) {
	dry := &hv.DryRunner{}
	c := cat()
	c.Network.Subnets = append(c.Network.Subnets, model.Subnet{Name: "lan_client", CIDR: "10.10.20.0/24", Gateway: "10.10.20.1"})
	c.Templates[0].Agent = 2
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: c,
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "pfsense", Template: "pfsense"}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(dry.Calls, "\n"), "--uartmode1 file") {
		t.Error("pfSense (agent 2) doit avoir un port série relié à un fichier")
	}
	if _, err := e.SetRelay("virtualbox", map[string]string{"lan_client": "10.10.20.5"}); err == nil {
		t.Error("serveur DHCP sur le même réseau : refus attendu")
	}
	res, err := e.SetRelay("virtualbox", map[string]string{"lan_client": "10.10.10.10"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Pending { // simulation : la VM n'est pas allumée
		t.Errorf("résultat inattendu : %+v", res)
	}
	st := e.loadEnv("virtualbox")
	if st.Request.Subnets[1].Relay != "10.10.10.10" {
		t.Errorf("relais non enregistré : %+v", st.Request.Subnets)
	}
	_, spec, _ := e.routerSpec(st)
	if !strings.Contains(spec.ConfigISO, "-patch-") {
		t.Errorf("CD de modification non enregistré : %s", spec.ConfigISO)
	}
	if !strings.Contains(strings.Join(dry.Calls, "\n"), spec.ConfigISO) {
		t.Error("CD de modification non inséré dans VirtualBox")
	}
	// pfSense créé avec une ancienne image : refus clair, rien n'est envoyé
	_ = e.updateState(EnvName("virtualbox"), "virtualbox", func(s *State) error { s.Specs[0].Agent = 0; return nil })
	if _, err := e.SetRelay("virtualbox", map[string]string{"lan_client": ""}); err == nil || !strings.Contains(err.Error(), "ancienne image") {
		t.Errorf("ancienne image : erreur attendue, obtenu %v", err)
	}
}

func TestWaitPatch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "serial.log")
	_ = os.WriteFile(p, []byte("bruit\r\nVMF|AGENT|2\r\nVMF|PATCH|A1|OK|relais DHCP actif : opt1 -> 10.10.10.10\r\nVMF|PATCH|B2|FAIL|le serveur DHCP de pfSense est actif sur lan\r\n"), 0o644)
	if ok, msg := waitPatch(p, "A1", time.Second); !ok || msg != "relais DHCP actif : opt1 -> 10.10.10.10" {
		t.Errorf("A1 : %v %q", ok, msg)
	}
	if ok, msg := waitPatch(p, "B2", time.Second); ok || !strings.Contains(msg, "actif sur lan") {
		t.Errorf("B2 : %v %q", ok, msg)
	}
	old := hv.Sleep
	hv.Sleep = func(time.Duration) {}
	defer func() { hv.Sleep = old }()
	if ok, msg := waitPatch(p, "C3", 10*time.Millisecond); ok || msg != "" {
		t.Errorf("C3 : %v %q", ok, msg)
	}
}

// Une VM ajoutée à un environnement existant (pfSense déjà là) reçoit le plan d'adressage complet dans son lab.json :
// le serveur DHCP en a besoin pour servir un autre réseau (derrière le relais de pfSense).
func TestAddedVMGetsSubnets(t *testing.T) {
	dry := &hv.DryRunner{}
	c := cat()
	c.Network.Subnets = append(c.Network.Subnets, model.Subnet{Name: "lan_client", CIDR: "10.10.20.0/24", Gateway: "10.10.20.1"})
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: c,
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "pfsense", Template: "pfsense"}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "srv", Template: "debian-cli", Subnet: "lan_server", IP: "10.10.10.253"}}}); err != nil {
		t.Fatal(err)
	}
	st := e.loadEnv("virtualbox")
	iso, err := os.ReadFile(st.Specs[1].ConfigISO)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"cidr": "10.10.20.0/24"`, `"gateway": "10.10.20.1"`, "LAB_SUBNETS='lan_server=10.10.10.0/24=10.10.10.1 lan_client=10.10.20.0/24=10.10.20.1'"} {
		if !strings.Contains(string(iso), want) {
			t.Errorf("CD de configuration de srv : %q absent", want)
		}
	}
}

func TestRelayWarnings(t *testing.T) {
	info := EnvInfo{
		Subnets: []SubnetInfo{{Name: "lan_server", CIDR: "10.10.10.0/24"}, {Name: "lan_client", CIDR: "10.10.20.0/24", Relay: "10.10.10.10"}},
		VMs:     []VMInfo{{Name: "srv", IP: "10.10.10.10", Net: "lan_server"}},
	}
	reqs := []model.VMRequest{{Name: "srv", Features: []string{"dhcp-server", "dns-server"}}}
	relayWarnings(&info, reqs)
	if w := info.Subnets[1].RelayWarn; !strings.Contains(w, "son propre réseau (lan_server)") || !strings.Contains(w, "10.10.20.50 à 10.10.20.150") {
		t.Errorf("sans plage : %q", w)
	}
	info.Subnets[1].RelayWarn = ""
	reqs[0].Params = map[string]string{"dhcp-server.range_start": "10.10.20.50"}
	relayWarnings(&info, reqs)
	if w := info.Subnets[1].RelayWarn; w != "" {
		t.Errorf("plage de lan_client : pas d'avertissement attendu, obtenu %q", w)
	}
	reqs[0].Features = []string{"dns-server"}
	relayWarnings(&info, reqs)
	if !strings.Contains(info.Subnets[1].RelayWarn, "Serveur DHCP") {
		t.Errorf("sans fonctionnalité : %q", info.Subnets[1].RelayWarn)
	}
	info.Subnets[1].Relay, info.Subnets[1].RelayWarn = "10.10.10.99", ""
	relayWarnings(&info, reqs)
	if !strings.Contains(info.Subnets[1].RelayWarn, "aucune VM") {
		t.Errorf("adresse inconnue : %q", info.Subnets[1].RelayWarn)
	}
}
