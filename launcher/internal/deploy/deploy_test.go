package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
)

type fakeNet struct{ downloads []string }

func (f *fakeNet) Bytes(rel string) ([]byte, error) { return []byte("#!/bin/sh\n"), nil }
func (f *fakeNet) Download(_ context.Context, rel, dest, sha string, p fetch.Progress) error {
	f.downloads = append(f.downloads, rel)
	os.MkdirAll(filepath.Dir(dest), 0o755)
	return os.WriteFile(dest, []byte("vmdk"), 0o644)
}

func cat() model.Catalog {
	hw := model.Hardware{CPUs: 2, MemoryMB: 1024, NICModel: "e1000", MaxNICs: 4, VBoxOSType: "Debian_64", VMwareGuest: "debian12-64"}
	return model.Catalog{
		Network: model.NetPlan{Subnets: []model.Subnet{{Name: "lan_server", CIDR: "10.10.10.0/24", Gateway: "10.10.10.1"}}},
		Templates: []model.Template{
			{ID: "pfsense", OS: "freebsd", Role: "router", Version: "v1", HW: hw, Disk: model.Disk{File: "templates/pfsense/v1/disk.vmdk"}},
			{ID: "debian-cli", OS: "linux", Role: "endpoint", Version: "v1", HW: hw, Disk: model.Disk{File: "templates/debian-cli/v1/disk.vmdk"}},
		},
	}
}

func TestDeployDryRunAndDestroy(t *testing.T) {
	dry := &hv.DryRunner{}
	fn := &fakeNet{}
	e := &Env{DataDir: t.TempDir(), Net: fn, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "a1", Template: "debian-cli", Subnet: "lan_server"},
		{Name: "a2", Template: "debian-cli", Subnet: "lan_server"},
		{Name: "fw", Template: "pfsense"},
	}}
	if _, err := e.Deploy(req, true); err != nil {
		t.Fatal(err)
	}
	if len(fn.downloads) != 2 {
		t.Fatalf("1 téléchargement par template attendu, obtenu %v", fn.downloads)
	}
	all := strings.Join(dry.Calls, "\n")
	// pfSense doit être créé et démarré en premier
	if strings.Index(all, "createvm --name vmf-tp1-fw") > strings.Index(all, "createvm --name vmf-tp1-a1") {
		t.Error("pfSense doit être créé avant les autres")
	}
	if strings.Index(all, "startvm vmf-tp1-fw") > strings.Index(all, "startvm vmf-tp1-a1") {
		t.Error("pfSense doit démarrer avant les autres")
	}
	if _, err := os.Stat(filepath.Join(e.DataDir, "labs", "tp1", "cfg", "vmf-tp1-a1.iso")); err != nil {
		t.Error("cfg.iso absent")
	}
	if _, err := e.Deploy(req, false); err == nil {
		t.Error("un second déploiement du même nom doit échouer")
	}
	if got := e.List(); len(got) != 1 || got[0] != "tp1" {
		t.Errorf("List = %v", got)
	}
	if err := e.Destroy("tp1"); err != nil {
		t.Fatal(err)
	}
	if len(e.List()) != 0 || !strings.Contains(strings.Join(dry.Calls, "\n"), "unregistervm vmf-tp1-a1 --delete") {
		t.Error("destroy incomplet")
	}
}

// Création interrompue : dossier sans state.json. Il doit pouvoir être supprimé, puis le nom réutilisé.
func TestDestroyBrokenLab(t *testing.T) {
	e := &Env{DataDir: t.TempDir()}
	dir := filepath.Join(e.DataDir, "labs", "tp2", "cfg")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := e.Destroy("tp2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.DataDir, "labs", "tp2")); !os.IsNotExist(err) {
		t.Fatal("le dossier du labo inachevé n'a pas été supprimé")
	}
	if err := e.Destroy("inconnu"); err == nil {
		t.Fatal("un labo inexistant doit donner une erreur")
	}
}

// Version 2 : pfSense d'abord, puis des VM ajoutées une par une dans le même environnement.
func TestEnvironmentAddOneByOne(t *testing.T) {
	old := hv.Sleep
	hv.Sleep = func(time.Duration) {}
	defer func() { hv.Sleep = old }()
	dry := &hv.DryRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}

	// sans pfSense, un réseau interne est refusé
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "srv", Template: "debian-cli", Subnet: "lan_server"}}}); err == nil {
		t.Fatal("réseau pfSense sans pfSense : aurait dû être refusé")
	}
	// 1) pfSense seul, avec son plan d'adressage
	plan := []model.Subnet{{Name: "lan_server", CIDR: "192.168.40.0/24", Gateway: "192.168.40.1"}}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", Subnets: plan, VMs: []model.VMRequest{{Name: "pfsense", Template: "pfsense"}}}); err != nil {
		t.Fatal(err)
	}
	// 2) puis une VM, 3) puis une autre : adresses successives, même réseau interne que pfSense
	for _, n := range []string{"srv", "srv2"} {
		if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: n, Template: "debian-cli", Subnet: "lan_server"}}}); err != nil {
			t.Fatal(n, err)
		}
	}
	info := e.Info("virtualbox")
	if info.Router != "pfsense" || len(info.VMs) != 3 || len(info.Subnets) != 1 || info.Subnets[0].Iface != "em1" {
		t.Fatalf("environnement inattendu : %+v", info)
	}
	ips := map[string]string{}
	for _, v := range info.VMs {
		ips[v.Name] = v.IP
	}
	if ips["srv"] != "192.168.40.10" || ips["srv2"] != "192.168.40.11" || ips["pfsense"] != "192.168.40.1" {
		t.Fatalf("adresses : %v", ips)
	}
	all := strings.Join(dry.Calls, "\n")
	if !strings.Contains(all, "createvm --name vmf-srv2") {
		t.Errorf("nom court attendu pour les VM d'environnement :\n%s", all)
	}
	st, _ := e.LoadState(EnvName("virtualbox"))
	net0 := st.Specs[0].NICs[1].InternalName
	if st.Specs[1].NICs[0].InternalName != net0 || st.Specs[2].NICs[0].InternalName != net0 {
		t.Fatal("les VM ajoutées plus tard doivent rejoindre le réseau interne de pfSense")
	}
	if net0 != "vmfactory-lan_server" || !st.Request.ShortNets {
		t.Fatalf("environnement neuf : réseau « vmfactory-lan_server » attendu, obtenu %q", net0)
	}
	// nom déjà pris, second pfSense : refusés
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "SRV", Template: "debian-cli"}}}); err == nil {
		t.Error("nom en double accepté")
	}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "fw2", Template: "pfsense"}}}); err == nil {
		t.Error("second pfSense accepté")
	}
	// suppression d'une seule VM, puis réutilisation de son adresse
	if err := e.VMAction("virtualbox", "srv", "destroy"); err != nil {
		t.Fatal(err)
	}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "web", Template: "debian-cli", Subnet: "lan_server"}}}); err != nil {
		t.Fatal(err)
	}
	for _, v := range e.Info("virtualbox").VMs {
		if v.Name == "web" && v.IP != "192.168.40.10" {
			t.Errorf("l'adresse libérée devrait être réutilisée : %s", v.IP)
		}
		if v.Name == "srv" {
			t.Error("srv aurait dû disparaître")
		}
	}
	// tout supprimer : l'environnement disparaît
	for _, n := range []string{"web", "srv2", "pfsense"} {
		if err := e.VMAction("virtualbox", n, "destroy"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(e.DataDir, "labs", EnvName("virtualbox"))); !os.IsNotExist(err) {
		t.Error("l'environnement vide aurait dû être supprimé")
	}
	if len(e.OldLabs()) != 0 {
		t.Error("aucun ancien labo attendu")
	}
}

// VM supprimée directement dans VirtualBox : retirée de la liste après 3 constats d'absence (pas avant).
type goneRunner struct {
	hv.DryRunner
	gone string
}

func (g *goneRunner) Run(name string, args ...string) (string, error) {
	g.DryRunner.Run(name, args...)
	if len(args) > 1 && args[0] == "showvminfo" && args[1] == g.gone {
		return "", fmt.Errorf("VBoxManage: error: Could not find a registered machine named '%s'", g.gone)
	}
	return "", nil
}

func TestForgetVMDeletedOutside(t *testing.T) {
	r := &goneRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: r, Bin: "VBoxManage"}, nil }}
	for _, n := range []string{"a", "b"} {
		if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: n, Template: "debian-cli"}}}); err != nil {
			t.Fatal(err)
		}
	}
	r.gone = "vmf-a"
	for i := 1; i <= 3; i++ {
		info := e.Info("virtualbox")
		if i < 3 && (len(info.VMs) != 2 || info.VMs[0].State != hv.StateMissing) {
			t.Fatalf("passage %d : « a » doit rester visible et marquée introuvable : %+v", i, info.VMs)
		}
		if i == 3 && (len(info.VMs) != 1 || info.VMs[0].Name != "b") {
			t.Fatalf("après 3 constats, « a » doit être oubliée : %+v", info.VMs)
		}
	}
}

// Étape 2 : disque plus grand dès la création, puis modification des ressources (jamais de réduction du disque).
func TestDiskAndResources(t *testing.T) {
	old := hv.Sleep
	hv.Sleep = func(time.Duration) {}
	defer func() { hv.Sleep = old }()
	c := cat()
	c.Templates[1].Disk.VirtualSize = 20 << 30 // debian-cli : 20 Go
	dry := &hv.DryRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: c,
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "a", Template: "debian-cli", DiskGB: 10}}}); err == nil {
		t.Fatal("un disque plus petit que le template doit être refusé")
	}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "a", Template: "debian-cli", DiskGB: 40}}}); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(dry.Calls, "\n"); !strings.Contains(all, "--resize 40960") {
		t.Fatalf("le disque aurait dû être agrandi à la création :\n%s", all)
	}
	if v := e.Info("virtualbox").VMs[0]; v.DiskGB != 40 {
		t.Fatalf("taille affichée : %d", v.DiskGB)
	}
	if err := e.Reconfigure("virtualbox", "a", 2, 2048, 30); err == nil {
		t.Fatal("réduction du disque acceptée")
	}
	dry.Calls = nil
	if err := e.Reconfigure("virtualbox", "a", 3, 2048, 60); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(dry.Calls, "\n")
	if !strings.Contains(all, "modifyvm vmf-a --cpus 3 --memory 2048") || !strings.Contains(all, "--resize 61440") {
		t.Fatalf("modification incomplète :\n%s", all)
	}
	if v := e.Info("virtualbox").VMs[0]; v.CPUs != 3 || v.MemoryMB != 2048 || v.DiskGB != 60 {
		t.Fatalf("état non mis à jour : %+v", v)
	}
}

// Environnement créé avant les noms de réseaux lisibles : ses nouvelles VM gardent l'ancien nom (même réseau que pfSense).
func TestEnvironmentKeepsOldNetNames(t *testing.T) {
	old := hv.Sleep
	hv.Sleep = func(time.Duration) {}
	defer func() { hv.Sleep = old }()
	dry := &hv.DryRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}
	plan := []model.Subnet{{Name: "lan_server", CIDR: "192.168.40.0/24", Gateway: "192.168.40.1"}}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", Subnets: plan, VMs: []model.VMRequest{{Name: "pfsense", Template: "pfsense"}}}); err != nil {
		t.Fatal(err)
	}
	// simule un état écrit par un ancien lanceur : pas de ShortNets, réseau « vmf-<id>-lan_server »
	st, _ := e.LoadState(EnvName("virtualbox"))
	st.Request.ShortNets = false
	oldName := "vmf-" + "abc123" + "-lan_server"
	for i := range st.Specs[0].NICs {
		if st.Specs[0].NICs[i].Kind == "internal" {
			st.Specs[0].NICs[i].InternalName = oldName
		}
	}
	if err := e.saveState(EnvName("virtualbox"), st); err != nil {
		t.Fatal(err)
	}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "srv", Template: "debian-cli", Subnet: "lan_server"}}}); err != nil {
		t.Fatal(err)
	}
	st, _ = e.LoadState(EnvName("virtualbox"))
	if got := st.Specs[1].NICs[0].InternalName; !strings.HasPrefix(got, "vmf-") || strings.HasPrefix(got, "vmfactory-") {
		t.Fatalf("environnement ancien : l'ancien format de nom doit être gardé, obtenu %q", got)
	}
}

// Mise à jour d'une VM dont une fonctionnalité n'existe plus pour son système : elle est retirée, pas de refus.
func TestKeepAvailableFeatures(t *testing.T) {
	c := cat()
	c.Features = append(c.Features,
		model.Feature{ID: "web-server", Scripts: map[string]string{"windows": "features/web-server/windows.ps1"}},
		model.Feature{ID: "dns-server", Scripts: map[string]string{"linux": "x", "windows": "y"}})
	e := &Env{DataDir: t.TempDir(), Catalog: c}
	got := e.keepAvailableFeatures(model.VMRequest{Template: "debian-cli", Features: []string{"web-server", "dns-server"}})
	if len(got) != 1 || got[0] != "dns-server" {
		t.Fatalf("seule dns-server doit rester pour une Debian : %v", got)
	}
}

// « Ne plus gérer » : seule une VM adoptée est retirée, sans action sur l'hyperviseur ; une VM créée est refusée.
func TestForgetAdoptedVM(t *testing.T) {
	old := hv.Sleep
	hv.Sleep = func(time.Duration) {}
	defer func() { hv.Sleep = old }()
	dry := &hv.DryRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}
	for _, n := range []string{"srv", "perso"} {
		if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: n, Template: "debian-cli"}}}); err != nil {
			t.Fatal(err)
		}
	}
	// « perso » devient une VM adoptée (créée hors de VM Factory)
	if err := e.updateState(EnvName("virtualbox"), "virtualbox", func(st *State) error {
		st.Specs[1].Adopted = true
		st.Request.VMs[1].Template = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.VMAction("virtualbox", "srv", "forget"); err == nil {
		t.Fatal("une VM créée par VM Factory ne doit pas pouvoir être « oubliée »")
	}
	before := len(dry.Calls)
	if err := e.VMAction("virtualbox", "perso", "forget"); err != nil {
		t.Fatal(err)
	}
	for _, c := range dry.Calls[before:] {
		if strings.Contains(c, "unregistervm") || strings.Contains(c, "controlvm") || strings.Contains(c, "modifyvm") {
			t.Fatalf("la VM retirée ne doit pas être touchée : %s", c)
		}
	}
	info := e.Info("virtualbox")
	if len(info.VMs) != 1 || info.VMs[0].Name != "srv" {
		t.Fatalf("seule srv doit rester : %+v", info.VMs)
	}
}

type cancelNet struct{ fakeNet }

func (cancelNet) Download(context.Context, string, string, string, fetch.Progress) error {
	return fetch.ErrCanceled
}

// Téléchargement annulé : aucune VM créée, rien d'enregistré, erreur reconnaissable par l'interface.
func TestAddVMsDownloadCanceled(t *testing.T) {
	dry := &hv.DryRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &cancelNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: dry, Bin: "VBoxManage"}, nil }}
	err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "a", Template: "debian-cli"}}})
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("attendu ErrCanceled, obtenu %v", err)
	}
	if vms := e.Info("virtualbox").VMs; len(vms) != 0 {
		t.Fatalf("aucune VM ne doit exister après l'annulation : %+v", vms)
	}
	for _, c := range dry.Calls {
		if strings.Contains(c, "createvm") || strings.Contains(c, "clonemedium") {
			t.Fatalf("commande de création lancée malgré l'annulation : %v", c)
		}
	}
}
