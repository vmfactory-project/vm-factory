package plan

import (
	"strings"
	"testing"

	"vmfactory/launcher/internal/model"
)

func TestFeatureConflict(t *testing.T) {
	cat := testCatalog()
	cat.Features = append(cat.Features,
		model.Feature{ID: "ad-ds", AppliesTo: []string{"linux"}, Scripts: map[string]string{"linux": "x"}, Conflicts: []string{"dns-server"}},
		model.Feature{ID: "dns-server", AppliesTo: []string{"linux"}, Scripts: map[string]string{"linux": "x"}})
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "dc", Template: "debian-cli", Subnet: "lan_server", Features: []string{"dns-server", "ad-ds"}},
	}}
	if _, err := Resolve(cat, req, fetch); err == nil || !strings.Contains(err.Error(), "incompatibles") {
		t.Fatalf("conflit non détecté : %v", err)
	}
	req.VMs[1].Features = []string{"ad-ds"}
	if _, err := Resolve(cat, req, fetch); err != nil {
		t.Fatal(err)
	}
}
