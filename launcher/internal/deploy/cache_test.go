package deploy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
)

func TestPruneCache(t *testing.T) {
	e := &Env{DataDir: t.TempDir(), Catalog: cat()}
	put := func(rel string, n int) {
		p := filepath.Join(e.DataDir, "cache", rel, "disk.vmdk")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, make([]byte, n), 0o644)
	}
	put("debian-cli/v0", 1000)   // ancienne version : à supprimer
	put("debian-cli/v1", 10)     // version publiée : à garder
	put("pfsense/v1", 10)        // version publiée : à garder
	put("ancien-modele/v3", 500) // modèle retiré du catalogue : à supprimer
	before := e.Cache().FreedBytes
	removed := e.PruneCache()
	if len(removed) != 2 {
		t.Fatalf("supprimés : %v", removed)
	}
	for _, keep := range []string{"debian-cli/v1", "pfsense/v1"} {
		if _, err := os.Stat(filepath.Join(e.DataDir, "cache", keep)); err != nil {
			t.Errorf("%s supprimé à tort", keep)
		}
	}
	if _, err := os.Stat(filepath.Join(e.DataDir, "cache", "ancien-modele")); err == nil {
		t.Error("dossier du modèle retiré resté en place")
	}
	if c := e.Cache(); c.FreedBytes-before != 1500 || c.SizeBytes != 20 {
		t.Errorf("cache : %+v", c)
	}
	// catalogue vide (serveur injoignable) : rien n'est supprimé
	e2 := &Env{DataDir: e.DataDir}
	if r := e2.PruneCache(); len(r) != 0 {
		t.Errorf("catalogue vide : %v supprimés", r)
	}
	// une création en cours bloque le nettoyage
	addMu.Lock()
	put("debian-cli/v0", 10)
	if r := e.PruneCache(); len(r) != 0 {
		t.Error("nettoyage pendant une création")
	}
	addMu.Unlock()
	if err := e.ClearCache(); err != nil || e.Cache().SizeBytes != 0 {
		t.Errorf("vidage : %v %+v", err, e.Cache())
	}
}

func TestCheckSpace(t *testing.T) {
	old := diskFree
	defer func() { diskFree = old }()
	c := cat()
	c.Templates[1].Disk.SizeBytes = 16 * gb // image de 16 Go, disque maximal 60 Go
	c.Templates[1].Disk.VirtualSize = 60 * gb
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: c}
	req := AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "srv", Template: "debian-cli"}}}
	e.Driver = func(string) (hv.Driver, error) { return &hv.VBox{R: &hv.DryRunner{}, Bin: "VBoxManage"}, nil }
	diskFree = func(string) int64 { return 10 * gb } // il faut 16 + 40 + 2 = 58 Go
	err := e.AddVMs(req)
	if err == nil || !strings.Contains(err.Error(), "espace disque insuffisant") || !strings.Contains(err.Error(), "58 Go") {
		t.Fatalf("attendu un refus (58 Go nécessaires) : %v", err)
	}
	diskFree = func(string) int64 { return 70 * gb }
	if err := e.AddVMs(req); err != nil {
		t.Fatalf("assez de place : %v", err)
	}
}

func TestCheckMemory(t *testing.T) {
	old := availMem
	defer func() { availMem = old }()
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: &hv.DryRunner{}, Bin: "VBoxManage"}, nil }}
	req := AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "srv", Template: "debian-cli", MemoryMB: 4096}}}
	availMem = func() int64 { return 3000 } // cas de Linux-infra : 4 Go demandés, 3 Go disponibles
	if err := e.AddVMs(req); err == nil || !strings.Contains(err.Error(), "mémoire insuffisante") || !strings.Contains(err.Error(), "4,0 Go") {
		t.Fatalf("attendu un refus : %v", err)
	}
	if len(e.Info("virtualbox").VMs) != 0 {
		t.Fatal("rien ne doit être créé")
	}
	req.VMs[0].MemoryMB = 2048
	if err := e.AddVMs(req); err != nil {
		t.Fatalf("2 Go sur 3 disponibles : %v", err)
	}
	availMem = func() int64 { return 1000 }
	if err := e.VMAction("virtualbox", "srv", "start"); err == nil {
		t.Error("démarrage sans mémoire : aurait dû être refusé")
	}
	availMem = func() int64 { return 0 } // inconnue : jamais bloquant
	if err := e.VMAction("virtualbox", "srv", "start"); err != nil {
		t.Error(err)
	}
}

// Pendant la copie du disque (longue pour Windows 11), la VM existe déjà dans VirtualBox (« éteinte ») :
// la liste doit afficher « en cours de création », pas « Éteinte ».
type hookRunner struct {
	hv.DryRunner
	onClone func()
}

func (h *hookRunner) Run(name string, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "clonemedium" && h.onClone != nil {
		h.onClone()
	}
	if len(args) > 0 && args[0] == "showvminfo" {
		return `VMState="poweroff"`, nil
	}
	return h.DryRunner.Run(name, args...)
}

func TestCreatingStateDuringDiskCopy(t *testing.T) {
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat()}
	r := &hookRunner{}
	e.Driver = func(string) (hv.Driver, error) { return &hv.VBox{R: r, Bin: "VBoxManage"}, nil }
	seen := ""
	r.onClone = func() {
		for _, v := range e.Info("virtualbox").VMs {
			if v.Name == "w11" {
				seen = v.State
			}
		}
	}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "w11", Template: "debian-cli"}}}); err != nil {
		t.Fatal(err)
	}
	if seen != "creating" {
		t.Fatalf("pendant la copie du disque : état %q, « creating » attendu", seen)
	}
	if v := e.Info("virtualbox").VMs[0]; v.State == "creating" {
		t.Error("après la création, l'état réel doit revenir")
	}
}

func TestInfoDomainOfController(t *testing.T) {
	c := cat()
	c.Features = append(c.Features, model.Feature{ID: "ad-ds", AppliesTo: []string{"linux"}, Scripts: map[string]string{"linux": ""},
		Params: []model.FeatureParam{{Key: "domain", Default: "lab.local"}}})
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: c,
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: &hv.DryRunner{}, Bin: "VBoxManage"}, nil }}
	for _, vm := range []model.VMRequest{
		{Name: "pfsense", Template: "pfsense"},
		{Name: "dc", Template: "debian-cli", Subnet: "lan_server", Features: []string{"ad-ds"}, Params: map[string]string{"ad-ds.domain": "labo.internal"}},
		{Name: "dc2", Template: "debian-cli", Subnet: "lan_server", Features: []string{"ad-ds"}},
	} {
		if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{vm}}); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]string{}
	for _, v := range e.Info("virtualbox").VMs {
		got[v.Name] = v.Domain
	}
	if got["dc"] != "labo.internal" || got["dc2"] != "lab.local" || got["pfsense"] != "" {
		t.Fatalf("domaines : %v", got)
	}
}

// Une VM d'un lot échoue à la création : celles déjà créées démarrent quand même.
type failSecondRunner struct {
	hv.DryRunner
	creates int
}

func (r *failSecondRunner) Run(name string, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "createvm" {
		if r.creates++; r.creates == 2 {
			return "", fmt.Errorf("VBoxManage: error: panne simulée")
		}
	}
	return r.DryRunner.Run(name, args...)
}

func TestBatchStartsCreatedVMsOnFailure(t *testing.T) {
	r := &failSecondRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: r, Bin: "VBoxManage"}, nil }}
	err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "a", Template: "debian-cli"}, {Name: "b", Template: "debian-cli"}}})
	if err == nil || !strings.Contains(err.Error(), "création de b") {
		t.Fatalf("erreur attendue sur b : %v", err)
	}
	if !strings.Contains(strings.Join(r.Calls, "\n"), "startvm vmf-a") {
		t.Errorf("a doit avoir démarré :\n%s", strings.Join(r.Calls, "\n"))
	}
}

// VM renommée dans VirtualBox : retrouvée par son UUID, jamais oubliée ni effacée.
type renameRunner struct {
	hv.DryRunner
	renamed bool
}

func (r *renameRunner) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	if len(args) > 1 && args[0] == "showvminfo" {
		switch {
		case args[1] == "1111-uuid" && r.renamed:
			return "name=\"test\"\nUUID=\"1111-uuid\"\nVMState=\"poweroff\"", nil
		case args[1] == "1111-uuid" || (args[1] == "vmf-a" && !r.renamed):
			return "name=\"vmf-a\"\nUUID=\"1111-uuid\"\nVMState=\"poweroff\"", nil
		}
		return "", fmt.Errorf("Could not find a registered machine named '%s'", args[1])
	}
	return "", nil
}

func TestRenamedVMFollowedByUUID(t *testing.T) {
	r := &renameRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: r, Bin: "VBoxManage"}, nil }}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "a", Template: "debian-cli"}}}); err != nil {
		t.Fatal(err)
	}
	r.renamed = true
	for i := 0; i < 5; i++ { // plus que la limite de constats d'absence
		e.Info("virtualbox")
	}
	info := e.Info("virtualbox")
	if len(info.VMs) != 1 || info.VMs[0].State != "off" || info.VMs[0].HVName != "test" {
		t.Fatalf("VM renommée : %+v", info.VMs)
	}
}

// VM hors VM Factory : démarrer / arrêter permis, suppression refusée ; adoption puis gestion normale.
type otherRunner struct {
	hv.DryRunner
	adopted bool
}

func (r *otherRunner) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	switch {
	case len(args) == 2 && args[0] == "list" && args[1] == "vms":
		return "\"Perso\" {pppp}", nil
	case len(args) > 1 && args[0] == "showvminfo" && args[1] == "pppp":
		return "name=\"Perso\"\nUUID=\"pppp\"\nostype=\"Windows11_64\"\ncpus=2\nmemory=2048\nVMState=\"poweroff\"", nil
	}
	return "", nil
}

func TestOtherVMActionsAndAdopt(t *testing.T) {
	old := availMem
	availMem = func() int64 { return 0 }
	defer func() { availMem = old }()
	r := &otherRunner{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: r, Bin: "VBoxManage"}, nil }}
	if o := e.Info("virtualbox").Others; len(o) != 1 || o[0].ID != "pppp" {
		t.Fatalf("autres : %+v", o)
	}
	if err := e.OtherAction("virtualbox", "pppp", "start"); err != nil || !strings.Contains(strings.Join(r.Calls, "\n"), "startvm pppp") {
		t.Fatalf("démarrage : %v", err)
	}
	if err := e.OtherAction("virtualbox", "pppp", "destroy"); err == nil {
		t.Fatal("suppression d'une VM non adoptée : doit être refusée")
	}
	if err := e.OtherAction("virtualbox", "inconnue", "start"); err == nil {
		t.Fatal("VM absente de la liste : refus attendu")
	}
	if err := e.Adopt(AdoptRequest{Hypervisor: "virtualbox", ID: "pppp", Net: "nat"}); err != nil {
		t.Fatal(err)
	}
	info := e.Info("virtualbox")
	if len(info.Others) != 0 || len(info.VMs) != 1 || !info.VMs[0].Adopted || info.VMs[0].OS != "windows" || info.VMs[0].Net != "nat" {
		t.Fatalf("après adoption : %+v / %+v", info.VMs, info.Others)
	}
	if err := e.Reconfigure("virtualbox", "Perso", 0, 0, 80); err == nil {
		t.Error("disque d'une VM adoptée : refus attendu")
	}
}

func TestImageVersionsAndRecreate(t *testing.T) {
	fn := &fakeNet{}
	e := &Env{DataDir: t.TempDir(), Net: fn, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: &hv.DryRunner{}, Bin: "VBoxManage"}, nil }}
	put := func(rel string) {
		p := filepath.Join(e.DataDir, "cache", rel, "disk.vmdk")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	put("debian-cli/v0") // ancienne version sur le PC ; la v1 est publiée mais pas téléchargée
	if r := e.PruneCache(); len(r) != 0 {
		t.Fatalf("l'ancienne version doit être gardée tant que la nouvelle n'est pas là : %v", r)
	}
	// l'utilisateur garde sa version : rien n'est téléchargé
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", KeepCached: []string{"debian-cli"}, VMs: []model.VMRequest{{Name: "a", Template: "debian-cli"}}}); err != nil {
		t.Fatal(err)
	}
	if len(fn.downloads) != 0 {
		t.Fatalf("téléchargement inattendu : %v", fn.downloads)
	}
	v := e.Info("virtualbox").VMs[0]
	if v.Version != "v0" || v.Update != "v1" {
		t.Fatalf("version %q, mise à jour %q", v.Version, v.Update)
	}
	// mise à jour : même VM, nouvelle image
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", Recreate: "a"}); err != nil {
		t.Fatal(err)
	}
	vms := e.Info("virtualbox").VMs
	if len(vms) != 1 || vms[0].Name != "a" || vms[0].Version != "v1" || vms[0].Update != "" || len(fn.downloads) != 1 {
		t.Fatalf("après mise à jour : %+v, téléchargements %v", vms, fn.downloads)
	}
	if r := e.PruneCache(); len(r) != 1 {
		t.Errorf("la v0 doit partir une fois la v1 présente : %v", r)
	}
	if err := e.DeleteImage("debian-cli", "../../x"); err == nil {
		t.Error("chemin hors du cache accepté")
	}
	if err := e.DeleteImage("debian-cli", "v1"); err != nil || e.Cache().SizeBytes != 0 {
		t.Errorf("suppression : %v", err)
	}
}
