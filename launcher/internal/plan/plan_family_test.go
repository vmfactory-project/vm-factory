package plan

import (
	"strings"
	"testing"

	"vmfactory/launcher/internal/model"
)

// Familles Linux : un modèle AlmaLinux (redhat) ne reçoit que les fonctionnalités prévues pour sa famille ;
// une fonctionnalité automatique non prévue est simplement ignorée.
func TestFeatureFamilies(t *testing.T) {
	cat := testCatalog()
	alma := cat.Templates[1]
	alma.ID, alma.Name, alma.Family = "almalinux", "AlmaLinux 10", "redhat"
	cat.Templates = append(cat.Templates, alma)
	cat.Features = append(cat.Features,
		model.Feature{ID: "default-account", Auto: true, AnyNetwork: true, AppliesTo: []string{"linux"},
			Scripts: map[string]string{"linux": "x"}, Families: []string{"debian", "ubuntu", "redhat"}},
		model.Feature{ID: "apt-only", Auto: true, AnyNetwork: true, AppliesTo: []string{"linux"}, Scripts: map[string]string{"linux": "y"}})
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "a1", Template: "almalinux", Subnet: "lan_server", Features: []string{"dhcp-server"}},
	}}
	if _, err := Resolve(cat, req, fetch); err == nil || !strings.Contains(err.Error(), "pas encore prévue pour AlmaLinux 10") {
		t.Fatalf("fonctionnalité Debian refusée attendue sur AlmaLinux : %v", err)
	}
	req.VMs[1].Features = nil
	lab, err := Resolve(cat, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	files := lab.VMs[1].ConfigFiles
	if _, ok := files["feature-default-account.sh"]; !ok {
		t.Error("default-account (toutes familles) doit être installée")
	}
	if _, ok := files["feature-apt-only.sh"]; ok {
		t.Error("une fonctionnalité automatique écrite pour Debian ne doit pas être envoyée à AlmaLinux")
	}
	// Debian (famille vide = debian) : tout reste comme avant
	req.VMs[1].Template = "debian-cli"
	lab, err = Resolve(cat, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lab.VMs[1].ConfigFiles["feature-apt-only.sh"]; !ok {
		t.Error("Debian doit garder les fonctionnalités sans « families »")
	}
}

func TestFamilyOK(t *testing.T) {
	deb := model.Template{OS: "linux"}
	mint := model.Template{OS: "linux", Family: "ubuntu"}
	win := model.Template{OS: "windows", Family: "x"}
	cases := []struct {
		f    []string
		t    model.Template
		want bool
	}{
		{nil, deb, true}, {nil, mint, false}, {[]string{"debian", "ubuntu"}, mint, true}, {nil, win, true}, {[]string{"redhat"}, deb, false},
	}
	for i, c := range cases {
		if got := model.FamilyOK(c.f, c.t); got != c.want {
			t.Errorf("cas %d : %v, attendu %v", i, got, c.want)
		}
	}
}
