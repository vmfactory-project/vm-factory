package hv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/plan"
)

func spec() VMSpec {
	return VMSpec{
		Name: "lf-tp1-fw", Dir: "/data/labs/tp1/lf-tp1-fw", OS: "freebsd", VBoxType: "FreeBSD_64", VMwareOS: "freebsd-64",
		CPUs: 2, MemoryMB: 1024, NICModel: "e1000", TemplateDisk: "/cache/pfsense/disk.vmdk", ConfigISO: "/data/labs/tp1/lf-tp1-fw/cfg.iso",
		NICs: []plan.NIC{{Kind: "nat"}, {Kind: "internal", Net: "lan_client", InternalName: "vmf-abc123-lan_client"}},
	}
}

func TestVBoxCommands(t *testing.T) {
	d := &DryRunner{}
	v := &VBox{R: d, Bin: "VBoxManage"}
	if err := v.Create(spec()); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(d.Calls, "\n")
	for _, want := range []string{
		"createvm --name lf-tp1-fw --ostype FreeBSD_64",
		"clonemedium disk /cache/pfsense/disk.vmdk",
		"--nic1 nat --nictype1 82540EM", "--nic2 intnet --intnet2 vmf-abc123-lan_client",
		"--firmware bios", "--rtcuseutc on",
		"storageattach lf-tp1-fw --storagectl SATA --port 1 --device 0 --type dvddrive",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("manque %q dans :\n%s", want, all)
		}
	}
	// createvm doit précéder clonemedium
	if strings.Index(all, "createvm") > strings.Index(all, "clonemedium") {
		t.Error("createvm doit venir avant clonemedium")
	}
}

func TestVMwareVMX(t *testing.T) {
	d := &DryRunner{}
	var written string
	v := &VMware{R: d, Vmrun: "vmrun", Vdisk: "vmware-vdiskmanager",
		WriteFile: func(p string, b []byte) error { written = string(b); return nil }}
	s := spec()
	s.Dir = t.TempDir()
	if err := v.Create(s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`guestOS = "freebsd-64"`, `ethernet0.connectionType = "nat"`, `ethernet1.connectionType = "pvn"`,
		`ethernet1.virtualDev = "e1000"`, `sata0:0.fileName = "disk.vmdk"`, `sata0:1.fileName = "cfg.iso"`, `memsize = "1024"`,
	} {
		if !strings.Contains(written, want) {
			t.Errorf("vmx : manque %s", want)
		}
	}
	if !strings.Contains(d.Calls[0], "-r /cache/pfsense/disk.vmdk -t 0") {
		t.Errorf("conversion disque inattendue : %v", d.Calls)
	}
	if a, b := pvnID("x"), pvnID("x"); a != b || len(a) != 47 {
		t.Errorf("pvnID instable ou mauvais format : %q", a)
	}
}

// Faux VBoxManage : « list hdds » renvoie une inscription périmée du disque du template.
type listRunner struct {
	DryRunner
	listing string
}

func (l *listRunner) Run(name string, args ...string) (string, error) {
	l.DryRunner.Run(name, args...)
	if len(args) >= 2 && args[0] == "list" && args[1] == "hdds" {
		return l.listing, nil
	}
	return "", nil
}

func TestVBoxForgetsStaleTemplate(t *testing.T) {
	r := &listRunner{listing: "UUID:           71e18cdd-026a-4293-8b27-a69ab5d4450d\nParent UUID:    base\nState:          created\nLocation:       /cache/pfsense/disk.vmdk\nStorage format: VMDK\n\nUUID:           11111111-0000-0000-0000-000000000000\nLocation:       /autre/disk.vdi\n"}
	v := &VBox{R: r, Bin: "VBoxManage"}
	if err := v.Create(spec()); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(r.Calls, "\n")
	close := strings.Index(all, "closemedium disk 71e18cdd-026a-4293-8b27-a69ab5d4450d")
	clone := strings.Index(all, "clonemedium disk /cache/pfsense/disk.vmdk")
	if close < 0 || clone < 0 || close > clone {
		t.Fatalf("l'inscription périmée doit être retirée avant le clonage :\n%s", all)
	}
	if strings.Contains(all, "11111111-0000") {
		t.Error("un autre disque a été désinscrit à tort")
	}
}

// Cas de « vmrun start » sous Windows : la commande se termine mais laisse un processus (VMware Workstation)
// qui hérite de sa sortie. Le lanceur ne doit pas attendre ce processus.
func TestExecRunnerDoesNotWaitForBackgroundChild(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh absent")
	}
	start := time.Now()
	out, err := ExecRunner{}.Run("sh", "-c", "sleep 20 & echo lance")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("le lanceur a attendu le processus en arrière-plan (%s)", d)
	}
	if out != "lance" {
		t.Fatalf("sortie inattendue : %q", out)
	}
}

// Faux VBoxManage : la VM est « running » aux deux premières interrogations, puis « poweroff ».
type stateRunner struct {
	DryRunner
	polls int
}

func (r *stateRunner) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	if len(args) > 0 && args[0] == "showvminfo" {
		r.polls++
		if r.polls <= 2 {
			return `VMState="running"`, nil
		}
		return `VMState="poweroff"`, nil
	}
	return "", nil
}

func TestVBoxDestroyWaitsForPowerOff(t *testing.T) {
	old := Sleep
	Sleep = func(time.Duration) {}
	defer func() { Sleep = old }()
	r := &stateRunner{}
	v := &VBox{R: r, Bin: "VBoxManage"}
	if err := v.Destroy(spec()); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(r.Calls, "\n")
	if r.polls != 3 || strings.Index(all, "controlvm") > strings.Index(all, "unregistervm") ||
		strings.LastIndex(all, "showvminfo") > strings.Index(all, "unregistervm") {
		t.Fatalf("il faut arrêter, attendre l'extinction, puis supprimer :\n%s", all)
	}
}

func TestVMwareForgetInventory(t *testing.T) {
	dir := t.TempDir()
	inv := filepath.Join(dir, "inventory.vmls")
	target := filepath.Join(dir, "labs", "tp1", "lf-tp1-a.vmx")
	other := filepath.Join(dir, "perso", "maVM.vmx")
	content := ".encoding = \"UTF-8\"\r\n" +
		"vmlist1.config = \"" + target + "\"\r\nvmlist1.DisplayName = \"lf-tp1-a\"\r\nvmlist1.ParentID = \"0\"\r\n" +
		"vmlist10.config = \"" + other + "\"\r\nvmlist10.DisplayName = \"maVM\"\r\n" +
		"index0.id = \"" + target + "\"\r\nindex0.field0.name = \"guest\"\r\n" +
		"index1.id = \"" + other + "\"\r\nindex.count = \"2\"\r\n"
	if err := os.WriteFile(inv, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	v := &VMware{Inventory: inv}
	if removed, err := v.forgetInventory(target); err != nil || !removed {
		t.Fatal("entrée non retirée", err)
	}
	b, _ := os.ReadFile(inv)
	got := string(b)
	if strings.Contains(got, "lf-tp1-a") || strings.Contains(got, "vmlist1.") || strings.Contains(got, "index0.") {
		t.Fatalf("l'entrée du labo est restée :\n%s", got)
	}
	for _, want := range []string{"vmlist10.config", "maVM", "index1.id", ".encoding", "\r\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("ligne supprimée à tort : %q\n%s", want, got)
		}
	}
	if _, err := os.Stat(inv + ".bak"); err != nil {
		t.Error("copie de sauvegarde absente")
	}
	// sans bibliothèque : aucune erreur
	if _, err := (&VMware{Inventory: filepath.Join(dir, "absent.vmls")}).forgetInventory(target); err != nil {
		t.Error(err)
	}
}

// Nettoyage différé : rien tant que Workstation est ouvert ; ensuite l'entrée est retirée,
// et la VM ne quitte la liste d'attente qu'au passage où on la trouve déjà absente.
func TestVMwareHousekeepWaitsForWorkstation(t *testing.T) {
	dir := t.TempDir()
	inv := filepath.Join(dir, "inventory.vmls")
	vmx := filepath.Join(dir, "lf-tp1-a.vmx")
	entry := "vmlist1.config = \"" + vmx + "\"\nvmlist1.DisplayName = \"lf-tp1-a\"\n"
	os.WriteFile(inv, []byte(entry), 0o644)
	v := &VMware{Inventory: inv, Pending: filepath.Join(dir, "pending.txt")}
	running := true
	old := WorkstationRunning
	WorkstationRunning = func() bool { return running }
	defer func() { WorkstationRunning = old }()

	v.forgetLater(vmx) // Workstation ouvert : rien ne bouge
	if b, _ := os.ReadFile(inv); !strings.Contains(string(b), "lf-tp1-a") {
		t.Fatal("la bibliothèque a été modifiée alors que Workstation était ouvert")
	}
	running = false
	v.Housekeep() // fermé : entrée retirée, VM gardée en attente pour vérification
	if b, _ := os.ReadFile(inv); strings.Contains(string(b), "lf-tp1-a") {
		t.Fatal("entrée non retirée")
	}
	if _, err := os.Stat(v.Pending); err != nil {
		t.Fatal("la VM doit rester en attente jusqu'à vérification")
	}
	os.WriteFile(inv, []byte(entry), 0o644) // Workstation a réécrit l'entrée en se fermant
	v.Housekeep()
	v.Housekeep() // déjà absente : la liste d'attente est vidée
	if b, _ := os.ReadFile(inv); strings.Contains(string(b), "lf-tp1-a") {
		t.Fatal("entrée réapparue non retirée")
	}
	if _, err := os.Stat(v.Pending); !os.IsNotExist(err) {
		t.Fatal("liste d'attente non vidée")
	}
}

func TestPickBridgeAdapter(t *testing.T) {
	listing := "Name:            VirtualBox Host-Only Ethernet Adapter\r\nIPAddress:       192.168.56.1\r\nStatus:          Up\r\n\r\n" +
		"Name:            Intel(R) Wi-Fi 6 AX201 160MHz\r\nIPAddress:       0.0.0.0\r\nStatus:          Down\r\n\r\n" +
		"Name:            vEthernet (Default Switch)\r\nIPAddress:       172.20.0.1\r\nStatus:          Up\r\n\r\n" +
		"Name:            Intel(R) Ethernet Connection I219-V\r\nIPAddress:       10.0.0.20\r\nStatus:          Up\r\n"
	if got := pickBridge(listing); got != "Intel(R) Ethernet Connection I219-V" {
		t.Fatalf("carte choisie : %q", got)
	}
	if got := pickBridge("Name: eth0\nIPAddress: 0.0.0.0\nStatus: Up\n"); got != "eth0" {
		t.Fatalf("à défaut d'IP, la première carte active doit être choisie : %q", got)
	}
}

func TestBridgedNIC(t *testing.T) {
	s := spec()
	s.NICs = []plan.NIC{{Kind: "bridged"}}
	r := &listRunner{listing: ""}
	v := &VBox{R: r, Bin: "VBoxManage", BridgeIf: "eth0"}
	if err := v.Create(s); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(r.Calls, "\n"); !strings.Contains(all, "--nic1 bridged --bridgeadapter1 eth0") {
		t.Fatalf("carte en pont absente :\n%s", all)
	}
	var vmx string
	w := &VMware{R: &DryRunner{}, Vmrun: "vmrun", Vdisk: "vdisk", WriteFile: func(p string, b []byte) error { vmx = string(b); return nil }}
	s.Dir = t.TempDir()
	if err := w.Create(s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(vmx, `ethernet0.connectionType = "bridged"`) {
		t.Fatalf("vmx sans pont :\n%s", vmx)
	}
}

func TestVMwareReconfigure(t *testing.T) {
	d := &DryRunner{}
	s := spec()
	s.Dir = t.TempDir()
	v := &VMware{R: d, Vmrun: "vmrun", Vdisk: "vmware-vdiskmanager"}
	if err := v.Create(s); err != nil {
		t.Fatal(err)
	}
	if err := v.Reconfigure(s, 4, 4096, 60); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(v.vmxPath(s))
	if !strings.Contains(string(b), `numvcpus = "4"`) || !strings.Contains(string(b), `memsize = "4096"`) || strings.Contains(string(b), `memsize = "1024"`) {
		t.Fatalf("vmx non modifié :\n%s", b)
	}
	if all := strings.Join(d.Calls, "\n"); !strings.Contains(all, "-x 60GB") {
		t.Fatalf("disque non agrandi :\n%s", all)
	}
}

// lockRunner imite VirtualBox juste après un arrêt : showvminfo et modifyvm échouent 3 fois (« locked »).
type lockRunner struct {
	Calls        []string
	info, modify int
}

func (r *lockRunner) Run(name string, args ...string) (string, error) {
	r.Calls = append(r.Calls, strings.Join(args, " "))
	locked := fmt.Errorf("VBoxManage: error: The machine 'lf-deb' is already locked for a session (or being unlocked) VBOX_E_INVALID_OBJECT_STATE")
	switch args[0] {
	case "showvminfo":
		if r.info++; r.info <= 3 {
			return "", locked
		}
		return `VMState="poweroff"` + "\nSessionState=\"unlocked\"", nil
	case "modifyvm":
		if r.modify++; r.modify <= 3 {
			return "", locked
		}
	}
	return "", nil
}

func TestVBoxReconfigureWaitsForUnlock(t *testing.T) {
	old := Sleep
	Sleep = func(time.Duration) {}
	defer func() { Sleep = old }()
	r := &lockRunner{}
	v := &VBox{R: r, Bin: "VBoxManage"}
	if err := v.Reconfigure(spec(), 2, 2048, 0); err != nil {
		t.Fatalf("la VM verrouillée quelques instants doit être attendue : %v\n%s", err, strings.Join(r.Calls, "\n"))
	}
	if r.info != 4 || r.modify != 4 {
		t.Fatalf("attente attendue (4 showvminfo, 4 modifyvm), obtenu %d / %d", r.info, r.modify)
	}
}

// Suivi de la configuration Windows (apport de Julien) : port série vers fichier, fenêtre ouverte à la fin.
func TestVBoxStatusSerialAndShow(t *testing.T) {
	d := &DryRunner{}
	v := &VBox{R: d, Bin: "VBoxManage"}
	s := spec()
	s.StatusFile = "/labs/tp1/status/vm.log"
	if err := v.Create(s); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(d.Calls, "\n"); !strings.Contains(all, "--uart1 0x3F8 4 --uartmode1 file /labs/tp1/status/vm.log") {
		t.Errorf("port série manquant :\n%s", all)
	}
	d2 := &DryRunner{}
	if err := (&VBox{R: d2, Bin: "VBoxManage"}).Create(spec()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(d2.Calls, "\n"), "--uart1") {
		t.Error("sans StatusFile, pas de port série")
	}
	// Show : VirtualBox ne sait pas attacher une fenêtre à une VM headless -> sauvegarde de l'état, puis relance avec fenêtre
	d3 := &showRunner{}
	if err := (&VBox{R: d3, Bin: "VBoxManage"}).Show(s); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(d3.Calls, "\n")
	save, gui := strings.Index(all, "controlvm lf-tp1-fw savestate"), strings.Index(all, "startvm lf-tp1-fw --type gui")
	if save < 0 || gui < save {
		t.Errorf("Show : sauvegarde puis démarrage avec fenêtre attendus :\n%s", all)
	}
	if err := (&VBox{R: &DryRunner{}, Bin: "VBoxManage"}).Show(s); err == nil {
		t.Error("Show sur une VM éteinte : erreur attendue (ne jamais l'allumer)")
	}
}

func TestVMwareStatusSerial(t *testing.T) {
	v := &VMware{R: &DryRunner{}, Vmrun: "vmrun", Vdisk: "vdm"}
	s := spec()
	if strings.Contains(v.vmx(s), "serial0") {
		t.Error("sans StatusFile, pas de port série")
	}
	s.StatusFile = `C:\labs\tp1\status\vm.log`
	out := v.vmx(s)
	for _, want := range []string{`serial0.present = "TRUE"`, `serial0.fileType = "file"`, `serial0.fileName = "C:\labs\tp1\status\vm.log"`} {
		if !strings.Contains(out, want) {
			t.Errorf("vmx : manque %s", want)
		}
	}
	if err := v.Show(s); err != nil {
		t.Error(err)
	}
}

// Création : VirtualBox garde la VM verrouillée juste après la copie du disque (constaté sous Proxmox).
type createLockRunner struct{ modify int }

func (r *createLockRunner) Run(name string, args ...string) (string, error) {
	if args[0] == "modifyvm" {
		if r.modify++; r.modify <= 4 {
			return "", fmt.Errorf("VBoxManage: error: The machine 'lf-pfsense' is already locked for a session (or being unlocked)")
		}
	}
	return "", nil
}

func TestVBoxCreateWaitsForUnlock(t *testing.T) {
	old := Sleep
	Sleep = func(time.Duration) {}
	defer func() { Sleep = old }()
	r := &createLockRunner{}
	if err := (&VBox{R: r, Bin: "VBoxManage"}).Create(spec()); err != nil {
		t.Fatalf("la création doit attendre la fin du verrou : %v", err)
	}
	if r.modify != 5 {
		t.Fatalf("modifyvm appelé %d fois, 5 attendues", r.modify)
	}
}

// Création interrompue puis recommencée au même endroit : le disque de la VM précédente est resté inscrit
// (« Cannot register the hard disk … because a hard disk … already exists », constaté sous Proxmox).
func TestVBoxForgetsStaleVMDisk(t *testing.T) {
	s := spec()
	r := &listRunner{listing: "UUID:           2531a822-f0ce-436e-bf36-8130bdc9117a\nLocation:       " + s.Dir + "/disk.vdi\n"}
	if err := (&VBox{R: r, Bin: "VBoxManage"}).Create(s); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(r.Calls, "\n")
	close := strings.Index(all, "closemedium disk 2531a822-f0ce-436e-bf36-8130bdc9117a")
	clone := strings.Index(all, "clonemedium disk")
	if close < 0 || close > clone {
		t.Fatalf("l'ancien disque de la VM doit être désinscrit avant la copie :\n%s", all)
	}
	r2 := &listRunner{listing: r.listing}
	if err := (&VBox{R: r2, Bin: "VBoxManage"}).Destroy(s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r2.Calls, "\n"), "closemedium disk 2531a822") {
		t.Errorf("la suppression doit aussi désinscrire le disque :\n%s", strings.Join(r2.Calls, "\n"))
	}
}

type kvmRunner struct{ DryRunner }

func (k *kvmRunner) Run(name string, args ...string) (string, error) {
	if args[0] == "startvm" {
		return "", fmt.Errorf("VBoxManage: error: VT-x is being used by another hypervisor (VERR_VMX_IN_VMX_ROOT_MODE)")
	}
	return "", nil
}

func TestVBoxStartExplainsKVM(t *testing.T) {
	err := (&VBox{R: &kvmRunner{}, Bin: "VBoxManage"}).Start(spec(), false)
	if err == nil || !strings.Contains(err.Error(), "blacklist kvm_intel") || !strings.Contains(err.Error(), "VERR_VMX_IN_VMX_ROOT_MODE") {
		t.Fatalf("message attendu en français avec la solution : %v", err)
	}
}

// showRunner : VM allumée, puis « sauvegardée » après savestate.
type showRunner struct {
	DryRunner
	saved bool
}

func (r *showRunner) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	switch {
	case len(args) > 2 && args[0] == "controlvm" && args[2] == "savestate":
		r.saved = true
	case args[0] == "showvminfo" && r.saved:
		return `VMState="saved"`, nil
	case args[0] == "showvminfo":
		return `VMState="running"`, nil
	}
	return "", nil
}

func TestToolsISOAttachedToWindows(t *testing.T) {
	old := ToolsISO
	defer func() { ToolsISO = old }()
	ToolsISO = func(...string) string { return "/usr/share/virtualbox/VBoxGuestAdditions.iso" }
	s := spec()
	s.OS = "windows"
	d := &DryRunner{}
	if err := (&VBox{R: d, Bin: "VBoxManage"}).Create(s); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(d.Calls, "\n")
	if !strings.Contains(all, "--portcount 3") || !strings.Contains(all, "--port 2 --device 0 --type dvddrive --medium /usr/share/virtualbox/VBoxGuestAdditions.iso") {
		t.Errorf("CD des Guest Additions attendu :\n%s", all)
	}
	vm := (&VMware{R: &DryRunner{}, Vmrun: "vmrun", Vdisk: "vdm"}).vmx(s)
	if !strings.Contains(vm, `sata0:2.fileName = "/usr/share/virtualbox/VBoxGuestAdditions.iso"`) {
		t.Errorf("vmx : CD des outils attendu\n%s", vm)
	}
	s.OS = "linux" // les images Linux ont déjà leurs outils
	d2 := &DryRunner{}
	(&VBox{R: d2, Bin: "VBoxManage"}).Create(s)
	if strings.Contains(strings.Join(d2.Calls, "\n"), "--port 2") {
		t.Error("pas de CD d'outils pour Linux")
	}
}

func TestRunProgress(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh absent")
	}
	if p := lastPercent("0%...10%...20%..."); p != 20 {
		t.Errorf("VBoxManage : %d", p)
	}
	if p := lastPercent("Converting: 35% done."); p != 35 {
		t.Errorf("vdiskmanager : %d", p)
	}
	var got []int
	out, err := ExecRunner{}.RunProgress(func(p int) { got = append(got, p) }, "sh", "-c", "printf '0%%...'; sleep 1.2; printf '50%%...'; sleep 1.2; printf '100%%'")
	if err != nil || !strings.Contains(out, "100%") {
		t.Fatal(out, err)
	}
	if len(got) < 2 || got[len(got)-1] != 100 {
		t.Errorf("avancement suivi : %v", got)
	}
}

// Sous Proxmox : « No drive attached to device slot 0 on port 1 » en attachant le CD de configuration (test 2).
type dvdRunner struct {
	DryRunner
	n int
}

func (r *dvdRunner) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	if args[0] == "storageattach" && strings.Contains(strings.Join(args, " "), "dvddrive") {
		if r.n++; r.n <= 2 {
			return "", fmt.Errorf("VBoxManage: error: No drive attached to device slot 0 on port 1 of controller 'SATA' VBOX_E_OBJECT_NOT_FOUND")
		}
	}
	return "", nil
}

func TestVBoxAttachDVDRetries(t *testing.T) {
	old := Sleep
	Sleep = func(time.Duration) {}
	defer func() { Sleep = old }()
	r := &dvdRunner{}
	if err := (&VBox{R: r, Bin: "VBoxManage"}).Create(spec()); err != nil {
		t.Fatalf("l'attachement du CD doit être réessayé : %v", err)
	}
}

type listVMsRunner struct{ DryRunner }

func (r *listVMsRunner) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	if len(args) == 2 && args[0] == "list" && args[1] == "vms" {
		return "\"lf-pfsense\" {aaaa}\n\"Ma VM perso\" {bbbb}\n\"test\" {cccc}", nil
	}
	if len(args) == 2 && args[1] == "runningvms" {
		return "\"Ma VM perso\" {bbbb}", nil
	}
	return "", nil
}

func TestVBoxOthersReadOnly(t *testing.T) {
	r := &listVMsRunner{}
	got := (&VBox{R: r, Bin: "VBoxManage"}).Others(map[string]bool{"lf-pfsense": true, "cccc": true})
	if len(got) != 1 || got[0].Name != "Ma VM perso" || got[0].State != StateRunning {
		t.Fatalf("autres VM : %+v", got)
	}
	for _, c := range r.Calls {
		if !strings.Contains(c, " list ") {
			t.Errorf("lecture seule : commande inattendue %s", c)
		}
	}
}

type guiSessRunner struct{ DryRunner }

func (r *guiSessRunner) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	if args[0] == "showvminfo" {
		return "VMState=\"running\"\nSessionName=\"GUI/Qt\"\n", nil
	}
	return "", nil
}

func TestShowWindowAlreadyOpen(t *testing.T) {
	r := &guiSessRunner{}
	err := (&VBox{R: r, Bin: "VBoxManage"}).Show(spec())
	if err == nil || !strings.Contains(err.Error(), "déjà ouverte") {
		t.Fatalf("erreur « déjà ouverte » attendue : %v", err)
	}
	if strings.Contains(strings.Join(r.Calls, "\n"), "savestate") {
		t.Error("une VM avec fenêtre ne doit jamais être mise en pause")
	}
}
