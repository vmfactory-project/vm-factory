package plan

import (
	"strings"
	"testing"

	"vmfactory/launcher/internal/model"
)

// VM « DomaineA » + domaine « domaineA.local » : NetBIOS DOMAINEA = nom de la machine, refusé par Windows.
func TestADDSNetbiosEqualsHostname(t *testing.T) {
	cat := testCatalog()
	cat.Features = append(cat.Features, model.Feature{ID: "ad-ds", AppliesTo: []string{"linux"}, Scripts: map[string]string{"linux": "x"},
		Params: []model.FeatureParam{{Key: "domain", Default: "labo.internal"}, {Key: "netbios"}}})
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "DomaineA", Template: "debian-cli", Subnet: "lan_server", Features: []string{"ad-ds"},
			Params: map[string]string{"ad-ds.domain": "domaineA.local"}},
	}}
	if _, err := Resolve(cat, req, fetch); err == nil || !strings.Contains(err.Error(), "NetBIOS du domaine (DOMAINEA)") {
		t.Fatalf("conflit NetBIOS / nom de machine non détecté : %v", err)
	}
	req.VMs[1].Params["ad-ds.netbios"] = "DOMA" // NetBIOS choisi à la main : accepté
	if _, err := Resolve(cat, req, fetch); err != nil {
		t.Fatal(err)
	}
	req.VMs[1].Params = map[string]string{"ad-ds.domain": "domaineA.local"}
	req.VMs[1].Name = "srv-dc" // autre nom de machine : accepté, majuscules du domaine sans importance
	if _, err := Resolve(cat, req, fetch); err != nil {
		t.Fatal(err)
	}
}
