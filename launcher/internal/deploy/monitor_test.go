package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
)

// runner sûr pour plusieurs goroutines (le suivi s'exécute en tâche de fond)
type safeRunner struct {
	mu    sync.Mutex
	calls []string
	off   bool // VM éteinte (showvminfo)
	saved bool // état sauvegardé (après « controlvm … savestate »)
}

func (r *safeRunner) Run(name string, args ...string) (string, error) {
	r.mu.Lock()
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	if len(args) > 2 && args[0] == "controlvm" && args[2] == "savestate" {
		r.saved = true
	}
	if len(args) > 0 && args[0] == "startvm" {
		r.saved = false
	}
	off, saved := r.off, r.saved
	r.mu.Unlock()
	if len(args) > 0 && args[0] == "showvminfo" {
		if saved {
			return `VMState="saved"`, nil
		}
		if off {
			return `VMState="poweroff"`, nil
		}
		return `VMState="running"`, nil
	}
	return "", nil
}
func (r *safeRunner) Spawn(name string, args ...string) error {
	_, err := r.Run(name, args...)
	return err
}
func (r *safeRunner) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.calls, "\n")
}

func TestParseStatus(t *testing.T) {
	b := []byte("bruit\r\nLF|STEP|0|3|Nom, réseau et mot de passe\r\nLF|STEP|1|3|Installation : Active Directory\r\n")
	st, ok := parseStatus(b)
	if !ok || st.Done || st.Step != 1 || st.Total != 3 || st.Text != "Installation : Active Directory" {
		t.Fatalf("parseStatus = %+v %v", st, ok)
	}
	st, ok = parseStatus(append(b, []byte("\x00LF|DONE|3|3|Terminé\r\n")...))
	if !ok || !st.Done || st.Step != 3 || st.Text != "Terminé" {
		t.Fatalf("DONE = %+v %v", st, ok)
	}
	for _, bad := range []string{"", "rien", "LF|STEP|x|3|a", "LF|AUTRE|1|3|a", "LF|STEP|1"} {
		if _, ok := parseStatus([]byte(bad)); ok {
			t.Errorf("%q ne doit pas être reconnu", bad)
		}
	}
}

func fastEnv() *Env {
	return &Env{Mon: NewMonitor(), Poll: 5 * time.Millisecond, NoSignal: 60 * time.Millisecond, MaxWait: time.Second}
}

func TestWatchOpensWindowWhenDone(t *testing.T) {
	r := &safeRunner{}
	drv := &hv.VBox{R: r, Bin: "VBoxManage"}
	f := filepath.Join(t.TempDir(), "srv.log")
	os.WriteFile(f, []byte("LF|STEP|1|2|Installation : Serveur DHCP\r\n"), 0o644)
	e := fastEnv()
	done := make(chan struct{})
	go func() { e.watch(drv, hv.VMSpec{Name: "vmf-t-srv", StatusFile: f}, true); close(done) }()
	time.Sleep(40 * time.Millisecond)
	if strings.Contains(r.all(), "savestate") {
		t.Fatal("la fenêtre ne doit pas s'ouvrir avant la fin")
	}
	if s := e.Mon.All()["vmf-t-srv"]; s.Step != 1 || s.Total != 2 || s.Done {
		t.Fatalf("avancement = %+v", s)
	}
	os.WriteFile(f, []byte("LF|STEP|1|2|x\r\nLF|DONE|2|2|Terminé\r\n"), 0o644)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("le suivi ne s'est pas arrêté")
	}
	if !strings.Contains(r.all(), "startvm vmf-t-srv --type gui") {
		t.Errorf("la fenêtre aurait dû s'ouvrir : %s", r.all())
	}
	if s := e.Mon.All()["vmf-t-srv"]; !s.Done {
		t.Errorf("état final = %+v", s)
	}
}

func TestWatchOpensWindowWithoutSignal(t *testing.T) { // agent ancien : aucune ligne reçue
	r := &safeRunner{}
	e := fastEnv()
	done := make(chan struct{})
	go func() {
		e.watch(&hv.VBox{R: r, Bin: "VBoxManage"}, hv.VMSpec{Name: "vmf-t-old", StatusFile: filepath.Join(t.TempDir(), "x.log")}, true)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pas d'ouverture de secours")
	}
	if !strings.Contains(r.all(), "startvm vmf-t-old --type gui") {
		t.Errorf("ouverture de secours manquante : %s", r.all())
	}
}

func TestWatchNoShowForVMware(t *testing.T) { // VMware : fenêtre déjà ouverte, on ne la rouvre pas
	r := &safeRunner{}
	e := fastEnv()
	f := filepath.Join(t.TempDir(), "w.log")
	os.WriteFile(f, []byte("LF|DONE|1|1|Terminé\r\n"), 0o644)
	e.watch(&hv.VMware{R: r, Vmrun: "vmrun", Vdisk: "d"}, hv.VMSpec{Name: "w", StatusFile: f}, false)
	if r.all() != "" {
		t.Errorf("aucune commande attendue : %s", r.all())
	}
	if !e.Mon.All()["w"].Done {
		t.Error("l'état devrait être terminé")
	}
}

func winCatalog() model.Catalog {
	hw := model.Hardware{CPUs: 2, MemoryMB: 1024, NICModel: "e1000", MaxNICs: 4, VBoxOSType: "Windows2022_64", VMwareGuest: "windows2022srv-64"}
	c := cat()
	c.Templates = append(c.Templates, model.Template{ID: "win-server-2025", OS: "windows", Role: "endpoint", Version: "v1", HW: hw, Disk: model.Disk{File: "templates/w/v1/disk.vmdk"}})
	return c
}

func TestAddWindowsHeadlessThenShow(t *testing.T) {
	r := &safeRunner{}
	e := fastEnv()
	e.DataDir, e.Net, e.Catalog, e.Quiet = t.TempDir(), &fakeNet{}, winCatalog(), true
	e.NoSignal = 300 * time.Millisecond
	e.Driver = func(string) (hv.Driver, error) { return &hv.VBox{R: r, Bin: "VBoxManage"}, nil }
	req := AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "w1", Template: "win-server-2025", Subnet: "lan_server"},
	}}
	if err := e.AddVMs(req); err != nil {
		t.Fatal(err)
	}
	all := r.all()
	if !strings.Contains(all, "--uart1 0x3F8 4 --uartmode1 file") || !strings.Contains(all, "status") {
		t.Errorf("le port série de suivi manque :\n%s", all)
	}
	if !strings.Contains(all, "startvm vmf-w1 --type headless") {
		t.Errorf("Windows doit démarrer sans fenêtre :\n%s", all)
	}
	if !strings.Contains(all, "startvm vmf-fw --type gui") {
		t.Errorf("pfSense garde sa fenêtre :\n%s", all)
	}
	// avancement visible dans l'état de l'environnement
	if v := findVM(e.Info("virtualbox"), "w1"); v == nil || v.Config == nil {
		t.Errorf("avancement absent de Info : %+v", v)
	}
	// aucun signal de l'agent -> ouverture de secours
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(r.all(), "startvm vmf-w1 --type gui") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(r.all(), "startvm vmf-w1 --type gui") {
		t.Errorf("fenêtre de secours non ouverte :\n%s", r.all())
	}
	// démarrage ultérieur (bouton « Démarrer ») : fenêtre normale, suivi seulement
	r2 := &safeRunner{}
	e.Driver = func(string) (hv.Driver, error) { return &hv.VBox{R: r2, Bin: "VBoxManage"}, nil }
	if err := e.VMAction("virtualbox", "w1", "start"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r2.all(), "--type headless") {
		t.Errorf("« Démarrer » : pas de démarrage headless :\n%s", r2.all())
	}
	e.Mon.forget("vmf-w1")
}

func TestWatchNeverRestartsStoppedVM(t *testing.T) { // VM éteinte pendant sa configuration : pas de fenêtre (qui la rallumerait)
	r := &safeRunner{off: true}
	e := fastEnv()
	e.watch(&hv.VBox{R: r, Bin: "VBoxManage"}, hv.VMSpec{Name: "vmf-x", StatusFile: filepath.Join(t.TempDir(), "x.log")}, true)
	if strings.Contains(r.all(), "savestate") {
		t.Errorf("une VM éteinte ne doit pas être rallumée :\n%s", r.all())
	}
}

func findVM(info EnvInfo, name string) *VMInfo {
	for i := range info.VMs {
		if info.VMs[i].Name == name {
			return &info.VMs[i]
		}
	}
	return nil
}

// Fenêtre ouverte par sécurité (pas de nouvelles), puis la VM se met à envoyer ses étapes : le suivi continue,
// et la fenêtre n'est pas rouverte à la fin.
func TestWatchContinuesAfterFallback(t *testing.T) {
	r := &safeRunner{}
	e := fastEnv()
	f := filepath.Join(t.TempDir(), "late.log")
	done := make(chan struct{})
	go func() {
		e.watch(&hv.VBox{R: r, Bin: "VBoxManage"}, hv.VMSpec{Name: "vmf-late", StatusFile: f}, true)
		close(done)
	}()
	time.Sleep(150 * time.Millisecond) // > NoSignal (60 ms) : ouverture de secours
	if !strings.Contains(r.all(), "startvm vmf-late --type gui") {
		t.Fatalf("ouverture de secours attendue :\n%s", r.all())
	}
	os.WriteFile(f, []byte("LF|STEP|2|3|Installation : ad-join\r\n"), 0o644)
	time.Sleep(50 * time.Millisecond)
	if s := e.Mon.All()["vmf-late"]; s.Done || s.Step != 2 {
		t.Fatalf("le suivi doit continuer après l'ouverture de secours : %+v", s)
	}
	os.WriteFile(f, []byte("LF|DONE|3|3|Terminé\r\n"), 0o644)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("le suivi ne s'est pas arrêté à la fin")
	}
	if n := strings.Count(r.all(), "--type gui"); n != 1 {
		t.Errorf("fenêtre ouverte %d fois, 1 attendue", n)
	}
}
