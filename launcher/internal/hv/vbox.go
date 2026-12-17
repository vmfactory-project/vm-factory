package hv

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type VBox struct {
	R   Runner
	Bin string // chemin de VBoxManage (vide = détection)
	// BridgeIf : carte du PC utilisée pour le mode Bridge (vide = détection automatique)
	BridgeIf string
}

func (v *VBox) Name() string { return "virtualbox" }

func (v *VBox) Available() (string, error) {
	if v.Bin != "" {
		return v.Bin, nil
	}
	var extra []string
	if runtime.GOOS == "windows" {
		extra = []string{
			filepath.Join(os.Getenv("VBOX_MSI_INSTALL_PATH"), "VBoxManage.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "Oracle", "VirtualBox", "VBoxManage.exe"),
		}
	} else {
		extra = []string{"/usr/bin/VBoxManage", "/usr/local/bin/VBoxManage"}
	}
	p := lookPathOr("VBoxManage", extra...)
	if p == "" {
		return "", fmt.Errorf("VirtualBox introuvable (VBoxManage). Installez VirtualBox 7.x")
	}
	v.Bin = p
	return p, nil
}

// uiBin : interface graphique d'une VM (VirtualBoxVM), installée à côté de VBoxManage ; vide si introuvable.
func (v *VBox) uiBin() string {
	name := "VirtualBoxVM"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	cands := []string{}
	if v.Bin != "" {
		cands = append(cands, filepath.Join(filepath.Dir(v.Bin), name))
	}
	if runtime.GOOS != "windows" {
		cands = append(cands, "/usr/lib/virtualbox/VirtualBoxVM", "/usr/bin/VirtualBoxVM")
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func (v *VBox) vm(args ...string) error {
	_, err := v.R.Run(v.Bin, args...)
	return err
}

// vmRetry : comme vm, mais réessaie (60 s au plus) tant que VirtualBox garde la VM verrouillée, ce qui arrive
// quelques secondes après une création, une copie de disque ou un arrêt — plus longtemps quand VirtualBox tourne
// lui-même dans une VM (Proxmox) : constaté sur « modifyvm » juste après la copie du disque de pfSense.
func (v *VBox) vmRetry(args ...string) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = v.vm(args...); err == nil || !vboxLocked(err) {
			return err
		}
		Sleep(3 * time.Second)
	}
	return err
}

// forgetMedium retire du registre de VirtualBox toute inscription du fichier path (sans supprimer le fichier).
// Les échecs sont sans gravité : il s'agit d'un nettoyage préventif.
func (v *VBox) forgetMedium(path string) { v.forgetMedia("hdds", "disk", path) }

// forgetDVD : idem pour un CD (le CD de configuration). Un ancien CD du même chemin, resté inscrit après la
// suppression d'une VM, empêcherait d'attacher le nouveau (VM recréée avec le même nom).
func (v *VBox) forgetDVD(path string) { v.forgetMedia("dvds", "dvd", path) }

func (v *VBox) forgetMedia(list, kind, path string) {
	out, err := v.R.Run(v.Bin, "list", list)
	if err != nil {
		return
	}
	for _, uuid := range mediaUUIDs(out, path) {
		_ = v.vm("closemedium", kind, uuid)
	}
}

// mediaUUIDs lit la sortie de « VBoxManage list hdds » et renvoie les UUID des disques situés à path.
func mediaUUIDs(listing, path string) []string {
	var ids []string
	uuid := ""
	for _, line := range strings.Split(listing, "\n") {
		k, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(k) {
		case "UUID":
			uuid = val
		case "Location":
			if uuid != "" && samePath(val, path) {
				ids = append(ids, uuid)
			}
		}
	}
	return ids
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// bridgeAdapter choisit la carte réseau du PC pour le mode Bridge : la première active, avec une adresse IP,
// en écartant les cartes virtuelles (VirtualBox, VMware, Hyper-V, Docker…).
func (v *VBox) bridgeAdapter() (string, error) {
	if v.BridgeIf != "" {
		return v.BridgeIf, nil
	}
	out, err := v.R.Run(v.Bin, "list", "bridgedifs")
	if err != nil {
		return "", err
	}
	if name := pickBridge(out); name != "" {
		v.BridgeIf = name
		return name, nil
	}
	if strings.TrimSpace(out) == "" { // simulation (--dry-run)
		return "carte-du-PC", nil
	}
	return "", fmt.Errorf("mode Bridge : aucune carte réseau active trouvée sur ce PC")
}

func pickBridge(listing string) string {
	virtual := []string{"virtualbox", "vmware", "hyper-v", "vethernet", "docker", "loopback", "tap", "vpn", "virbr", "vmnet"}
	var fallback string
	for _, block := range strings.Split(strings.ReplaceAll(listing, "\r\n", "\n"), "\n\n") {
		f := map[string]string{}
		for _, line := range strings.Split(block, "\n") {
			if k, val, ok := strings.Cut(line, ":"); ok {
				f[strings.TrimSpace(k)] = strings.TrimSpace(val)
			}
		}
		name := f["Name"]
		if name == "" || f["Status"] != "Up" {
			continue
		}
		low := strings.ToLower(name)
		isVirtual := false
		for _, w := range virtual {
			if strings.Contains(low, w) {
				isVirtual = true
			}
		}
		if isVirtual {
			continue
		}
		if ip := f["IPAddress"]; ip != "" && ip != "0.0.0.0" {
			return name
		}
		if fallback == "" {
			fallback = name
		}
	}
	return fallback
}

// WANAddr : sous VirtualBox, une carte en NAT reçoit toujours 10.0.2.15 (réseau NAT propre à chaque VM).
func (v *VBox) WANAddr(s VMSpec) string {
	if len(s.NICs) > 0 && s.NICs[0].Kind == "nat" {
		return "10.0.2.15"
	}
	return ""
}

func vboxGraphics(os string) (ctrl string, vram string) {
	switch os {
	case "windows":
		return "vboxsvga", "128"
	case "linux":
		return "vmsvga", "64"
	}
	return "vboxvga", "16"
}

// ref : identifiant à passer à VBoxManage. L'UUID de la VM quand il est connu : il ne change pas si l'utilisateur
// renomme la VM dans VirtualBox (sinon, VM Factory la croirait supprimée).
func (v *VBox) ref(s VMSpec) string {
	if s.ID != "" {
		return s.ID
	}
	return s.Name
}

// IDOf : UUID de la VM dans VirtualBox (vide si inconnue).
func (v *VBox) IDOf(s VMSpec) string {
	out, err := runQuiet(v.R, v.Bin, "showvminfo", v.ref(s), "--machinereadable")
	if err != nil {
		return ""
	}
	return infoValue(out, "UUID")
}

// CurrentName : nom actuel de la VM dans VirtualBox (l'utilisateur a pu la renommer).
func (v *VBox) CurrentName(s VMSpec) string {
	out, err := runQuiet(v.R, v.Bin, "showvminfo", v.ref(s), "--machinereadable")
	if err != nil {
		return ""
	}
	return infoValue(out, "name")
}

// DiskInUse : le disque de la VM est-il encore inscrit dans VirtualBox (VM déplacée ou renommée) ?
// Dans le doute (VirtualBox ne répond pas), on répond oui : on ne supprime jamais un disque par erreur.
func (v *VBox) DiskInUse(s VMSpec) bool {
	out, err := runQuiet(v.R, v.Bin, "list", "hdds")
	if err != nil {
		return true
	}
	return len(mediaUUIDs(out, filepath.Join(s.Dir, "disk.vdi"))) > 0
}

func infoValue(out, key string) string {
	for _, l := range strings.Split(out, "\n") {
		if k, val, ok := strings.Cut(strings.TrimSpace(l), "="); ok && k == key {
			return strings.Trim(val, `"`)
		}
	}
	return ""
}

func (v *VBox) Create(s VMSpec) error {
	if _, err := v.Available(); err != nil {
		return err
	}
	disk := filepath.Join(s.Dir, "disk.vdi")
	// 1) VM (VirtualBox crée lui-même son dossier <basefolder>/<nom>)
	if err := v.vm("createvm", "--name", s.Name, "--ostype", s.VBoxType, "--basefolder", filepath.Dir(s.Dir), "--register"); err != nil {
		return err
	}
	// 2) Copie propre du disque du template (le template reste intact et partagé).
	// Le VMDK compressé n'a pas d'identifiant (UUID) propre : VirtualBox lui en invente un à chaque ouverture.
	// S'il reste inscrit dans le registre de VirtualBox (labo précédent interrompu…), le clonage suivant échoue
	// (« UUID … does not match the value … stored in the media registry »). On le désinscrit donc avant ET après.
	v.forgetMedium(s.TemplateDisk)
	// Restes d'une création interrompue au même endroit (VM du même nom supprimée avant que son disque soit
	// attaché) : disque encore inscrit dans le registre de VirtualBox et/ou fichier présent -> « already exists ».
	v.forgetMedium(disk)
	_ = os.Remove(disk)
	if _, err := runProgress(v.R, s.Progress, v.Bin, "clonemedium", "disk", s.TemplateDisk, disk, "--format", "VDI"); err != nil {
		return err
	}
	v.forgetMedium(s.TemplateDisk)
	if s.DiskGB > 0 { // disque plus grand que celui du template
		if err := v.vmRetry("modifymedium", "disk", disk, "--resize", strconv.Itoa(s.DiskGB*1024)); err != nil {
			return err
		}
	}

	gc, vram := vboxGraphics(s.OS)
	args := []string{"modifyvm", v.ref(s),
		"--memory", strconv.Itoa(s.MemoryMB), "--cpus", strconv.Itoa(s.CPUs),
		"--firmware", "bios", "--ioapic", "on",
		"--graphicscontroller", gc, "--vram", vram, "--accelerate-3d", "off",
		"--boot1", "disk", "--boot2", "dvd", "--boot3", "none", "--boot4", "none",
		"--audio-driver", "none", "--clipboard-mode", "bidirectional",
		"--rtcuseutc", map[bool]string{true: "off", false: "on"}[s.OS == "windows"],
	}
	if p := s.SerialPath(); p != "" { // port série COM1 de la VM -> fichier de l'hôte (suivi de l'installation, sans outils invités)
		args = append(args, "--uart1", "0x3F8", "4", "--uartmode1", "file", p)
	}
	for i, n := range s.NICs {
		k := strconv.Itoa(i + 1)
		model := "82540EM"
		switch n.Kind {
		case "nat":
			args = append(args, "--nic"+k, "nat", "--nictype"+k, model, "--cableconnected"+k, "on")
		case "bridged":
			ifname, err := v.bridgeAdapter()
			if err != nil {
				return err
			}
			args = append(args, "--nic"+k, "bridged", "--bridgeadapter"+k, ifname, "--nictype"+k, model, "--cableconnected"+k, "on")
		case "internal":
			args = append(args, "--nic"+k, "intnet", "--intnet"+k, n.InternalName, "--nictype"+k, model,
				"--nicpromisc"+k, "allow-all", "--cableconnected"+k, "on")
		}
	}
	if err := v.vmRetry(args...); err != nil {
		return err
	}
	// 3) Stockage : SATA, disque + lecteur CD de configuration
	tools := v.toolsISO(s)
	ports := "2"
	if tools != "" {
		ports = "3"
	}
	if err := v.vmRetry("storagectl", v.ref(s), "--name", "SATA", "--add", "sata", "--controller", "IntelAhci", "--portcount", ports, "--bootable", "on"); err != nil {
		return err
	}
	if err := v.vmRetry("storageattach", v.ref(s), "--storagectl", "SATA", "--port", "0", "--device", "0", "--type", "hdd", "--medium", disk); err != nil {
		return err
	}
	v.forgetDVD(s.ConfigISO)
	if err := v.attachDVD(v.ref(s), "1", s.ConfigISO); err != nil {
		return err
	}
	if tools != "" { // Guest Additions : installées au premier démarrage (fonctionnalité guest-tools)
		return v.attachDVD(v.ref(s), "2", tools)
	}
	return nil
}

// SetConfigISO remplace le CD de configuration (port 1), VM allumée ou non : VirtualBox change le disque
// comme on change un CD dans un lecteur, et l'agent de pfSense le lit dans les 20 secondes.
func (v *VBox) SetConfigISO(s VMSpec, iso string) error {
	v.forgetDVD(iso)
	err := v.attachDVD(v.ref(s), "1", iso, "--forceunmount") // le système invité a peut-être verrouillé le lecteur
	if err == nil && s.ConfigISO != "" && s.ConfigISO != iso {
		v.forgetDVD(s.ConfigISO)
	}
	return err
}

func (v *VBox) LiveMedia() bool { return true }

// attachDVD attache un CD. Sous Proxmox (VirtualBox dans une VM), VirtualBox croit parfois un instant qu'un lecteur
// existe déjà sur le port (« No drive attached to device slot 0 on port 1 ») : comme pour le verrou, on réessaie.
func (v *VBox) attachDVD(name, port, medium string, extra ...string) error {
	var err error
	for i := 0; i < 20; i++ {
		err = v.vm(append([]string{"storageattach", name, "--storagectl", "SATA", "--port", port, "--device", "0", "--type", "dvddrive", "--medium", medium}, extra...)...)
		if err == nil || !(vboxLocked(err) || strings.Contains(err.Error(), "No drive attached") || strings.Contains(err.Error(), "VBOX_E_OBJECT_NOT_FOUND")) {
			return err
		}
		Sleep(3 * time.Second)
	}
	return err
}

// toolsISO : ISO des Guest Additions de VirtualBox, pour les VM Windows (vide si introuvable ou autre système).
func (v *VBox) toolsISO(s VMSpec) string {
	if s.OS != "windows" {
		return ""
	}
	return ToolsISO(filepath.Join(filepath.Dir(v.Bin), "VBoxGuestAdditions.iso"),
		"/usr/share/virtualbox/VBoxGuestAdditions.iso", "/usr/lib/virtualbox/additions/VBoxGuestAdditions.iso",
		"/opt/VirtualBox/additions/VBoxGuestAdditions.iso", "/Applications/VirtualBox.app/Contents/MacOS/VBoxGuestAdditions.iso")
}

// Show ouvre la fenêtre d'une VM démarrée sans fenêtre. VirtualBox ne sait pas attacher une fenêtre à une VM headless
// (« Échec de l'ouverture de session », constaté sous Proxmox) : on sauvegarde son état (comme une mise en veille,
// quelques secondes), puis on la relance avec sa fenêtre. Le système invité reprend où il en était.
// Les VM démarrées en mode détachable (« separate », lanceurs du 18/11/2026) : l'interface se rattache sans interruption.
// Le mode détachable n'est plus utilisé au démarrage : il casse le copier-coller entre le PC et la VM (constaté sous Linux).
func (v *VBox) Show(s VMSpec) error {
	if st := v.State(s); st != StateRunning {
		return fmt.Errorf("la VM %s n'est pas allumée", s.Name)
	}
	sess := ""
	if out, err := runQuiet(v.R, v.Bin, "showvminfo", v.ref(s), "--machinereadable"); err == nil {
		for _, l := range strings.Split(out, "\n") {
			if k, val, ok := strings.Cut(strings.TrimSpace(l), "="); ok && k == "SessionName" {
				sess = strings.ToLower(strings.Trim(val, `"`))
			}
		}
	}
	switch {
	case strings.Contains(sess, "separate"):
		if ui := v.uiBin(); ui != "" {
			return spawn(v.R, ui, "--startvm", v.ref(s), "--separate")
		}
	case sess != "" && !strings.Contains(sess, "headless"):
		return fmt.Errorf("la fenêtre de %s est déjà ouverte : cherchez-la dans la barre des tâches", s.Name)
	}
	if err := v.vmRetry("controlvm", v.ref(s), "savestate"); err != nil {
		return err
	}
	for i := 0; i < 120; i++ { // 4 Go de mémoire à écrire : jusqu'à 2 minutes sur un disque lent
		out, err := runQuiet(v.R, v.Bin, "showvminfo", v.ref(s), "--machinereadable")
		if err == nil && (strings.Contains(out, `VMState="saved"`) || !strings.Contains(out, "VMState=")) {
			break
		}
		Sleep(time.Second)
	}
	return v.vmRetry("startvm", v.ref(s), "--type", "gui")
}

func (v *VBox) Start(s VMSpec, headless bool) error {
	// Fenêtre normale (« gui ») : le mode détachable (« separate ») casse le presse-papier partagé (constaté sous Linux).
	t := "gui"
	if headless {
		t = "headless"
	}
	// Juste après storageattach/modifyvm, VirtualBox peut encore tenir le verrou de la VM quelques secondes
	// (« already locked by a session ») : on réessaie au lieu d'échouer.
	err := v.vmRetry("startvm", v.ref(s), "--type", t)
	if err != nil && (strings.Contains(err.Error(), "VERR_VMX_IN_VMX_ROOT_MODE") || strings.Contains(err.Error(), "VERR_SVM_IN_USE")) {
		// Linux 6.12 et plus (Debian 13, Ubuntu 25.04…) : le module KVM réserve la virtualisation dès son chargement.
		return fmt.Errorf("VirtualBox ne peut pas démarrer de VM : la virtualisation du processeur est déjà prise par KVM (autre hyperviseur de Linux). "+
			"Solution : dans un terminal, « sudo modprobe -r kvm_intel kvm_amd kvm », puis, pour que ce soit définitif, "+
			"« printf 'blacklist kvm_intel\\nblacklist kvm_amd\\nblacklist kvm\\n' | sudo tee /etc/modprobe.d/blacklist-kvm.conf » "+
			"et « sudo update-initramfs -u ». Cliquez ensuite sur « Démarrer ». (Détail : %v)", err)
	}
	return err
}

// vboxLocked : erreur passagère due à un verrou de VirtualBox sur la VM, qu'il suffit de réessayer. Le 15/12, sous
// VirtualBox, « storagectl » juste après la copie du disque de Debian GUI a échoué avec « was unlocked unexpectedly
// while attempting to share its session » (VBOX_E_INVALID_SESSION_STATE) : le verrou venait d'être relâché.
func vboxLocked(err error) bool {
	m := err.Error()
	return strings.Contains(m, "already locked") || strings.Contains(m, "VBOX_E_INVALID_OBJECT_STATE") ||
		strings.Contains(m, "unlocked unexpectedly") || strings.Contains(m, "VBOX_E_INVALID_SESSION_STATE")
}

// Stop demande un arrêt propre (bouton d'alimentation ACPI) et force l'extinction après 60 s (4 minutes pour
// Windows : un contrôleur de domaine met souvent plus d'une minute à s'arrêter, et le couper en plein arrêt
// risque d'abîmer l'Active Directory).
func (v *VBox) Stop(s VMSpec) error {
	if v.State(s) != StateRunning {
		return nil
	}
	wait := 60
	if s.OS == "windows" {
		wait = 240
	}
	if err := v.vm("controlvm", v.ref(s), "acpipowerbutton"); err == nil {
		for i := 0; i < wait; i++ {
			// pendant l'arrêt, VirtualBox peut répondre « inconnu » : on attend un état franc
			if st := v.State(s); st == StateOff || st == StateMissing {
				return nil
			}
			Sleep(time.Second)
		}
	}
	return v.vmRetry("controlvm", v.ref(s), "poweroff")
}

func (v *VBox) Reconfigure(s VMSpec, cpus, memMB, diskGB int) error {
	v.waitOff(v.ref(s)) // juste après un arrêt, VirtualBox garde la VM verrouillée quelques instants
	if cpus > 0 || memMB > 0 {
		args := []string{"modifyvm", v.ref(s)}
		if cpus > 0 {
			args = append(args, "--cpus", strconv.Itoa(cpus))
		}
		if memMB > 0 {
			args = append(args, "--memory", strconv.Itoa(memMB))
		}
		if err := v.vmRetry(args...); err != nil {
			return err
		}
	}
	if diskGB > 0 {
		return v.vmRetry("modifymedium", "disk", filepath.Join(s.Dir, "disk.vdi"), "--resize", strconv.Itoa(diskGB*1024))
	}
	return nil
}

// State lit l'état de la VM dans VirtualBox.
func (v *VBox) State(s VMSpec) string {
	out, err := runQuiet(v.R, v.Bin, "showvminfo", v.ref(s), "--machinereadable")
	if err != nil {
		if strings.Contains(err.Error(), "Could not find a registered machine") {
			return StateMissing // VM supprimée de VirtualBox
		}
		return StateUnknown // VirtualBox occupé ou injoignable : ne rien conclure
	}
	for _, st := range []string{"running", "paused", "starting", "stopping", "restoring", "saving"} {
		if strings.Contains(out, `VMState="`+st+`"`) {
			return StateRunning
		}
	}
	return StateOff
}

// Destroy éteint la VM, attend qu'elle soit réellement arrêtée (sinon ses fichiers restent verrouillés,
// surtout sous Windows), puis la désinscrit et efface ses fichiers. Plusieurs tentatives si VirtualBox est lent.
func (v *VBox) Destroy(s VMSpec) error {
	_ = v.vm("controlvm", v.ref(s), "poweroff") // suppression : inutile d'attendre un arrêt propre
	v.waitOff(v.ref(s))
	// Le CD des Guest Additions est partagé par toutes les VM : on le détache avant « --delete » pour ne jamais l'effacer.
	_ = v.vm("storageattach", v.ref(s), "--storagectl", "SATA", "--port", "2", "--device", "0", "--type", "dvddrive", "--medium", "none")
	var err error
	for i := 0; i < 5; i++ {
		if err = v.vm("unregistervm", v.ref(s), "--delete"); err == nil {
			v.forgetDVD(s.ConfigISO)
			v.forgetMedium(filepath.Join(s.Dir, "disk.vdi")) // disque jamais attaché (création interrompue)
			return nil
		}
		if strings.Contains(err.Error(), "Could not find a registered machine") {
			v.forgetDVD(s.ConfigISO)
			v.forgetMedium(filepath.Join(s.Dir, "disk.vdi"))
			return nil // déjà supprimée (ou jamais créée)
		}
		Sleep(2 * time.Second)
	}
	return err
}

// waitOff attend (30 s au plus) que la VM soit éteinte et que VirtualBox l'ait libérée.
func (v *VBox) waitOff(name string) {
	for i := 0; i < 30; i++ {
		out, err := runQuiet(v.R, v.Bin, "showvminfo", name, "--machinereadable")
		if err != nil {
			if strings.Contains(err.Error(), "Could not find a registered machine") {
				return // VM inconnue
			}
			Sleep(time.Second) // VirtualBox occupé (VM en cours d'arrêt) : on attend encore
			continue
		}
		if !strings.Contains(out, "VMState=") {
			return // simulation
		}
		if !strings.Contains(out, `VMState="running"`) && !strings.Contains(out, `VMState="stopping"`) &&
			!strings.Contains(out, `VMState="paused"`) && !strings.Contains(out, `SessionState="locked"`) {
			return
		}
		Sleep(time.Second)
	}
}

// Others : VM de VirtualBox inconnues de VM Factory (ni leur UUID ni leur nom ne figurent dans known). Lecture seule.
func (v *VBox) Others(known map[string]bool) []OtherVM {
	all, err := runQuiet(v.R, v.Bin, "list", "vms")
	if err != nil {
		return nil
	}
	run, _ := runQuiet(v.R, v.Bin, "list", "runningvms")
	out := []OtherVM{}
	for _, l := range strings.Split(all, "\n") {
		name, uuid, ok := parseVMLine(l)
		if !ok || known[uuid] || known[name] {
			continue
		}
		st := StateOff
		if strings.Contains(run, "{"+uuid+"}") {
			st = StateRunning
		}
		out = append(out, OtherVM{ID: uuid, Name: name, State: st})
	}
	return out
}

// parseVMLine lit une ligne de « VBoxManage list vms » : "nom" {uuid}
func parseVMLine(l string) (name, uuid string, ok bool) {
	l = strings.TrimSpace(l)
	i, j := strings.LastIndex(l, "{"), strings.LastIndex(l, "}")
	if !strings.HasPrefix(l, `"`) || i < 0 || j < i {
		return "", "", false
	}
	return strings.TrimSuffix(strings.TrimSpace(l[1:i]), `"`), l[i+1 : j], true
}

// OtherSpec : description d'une VM hors VM Factory (pour la piloter ou l'adopter).
func (v *VBox) OtherSpec(id string) (VMSpec, error) {
	out, err := runQuiet(v.R, v.Bin, "showvminfo", id, "--machinereadable")
	if err != nil {
		return VMSpec{}, fmt.Errorf("VM introuvable dans VirtualBox")
	}
	cpus, _ := strconv.Atoi(infoValue(out, "cpus"))
	mem, _ := strconv.Atoi(infoValue(out, "memory"))
	return VMSpec{Name: infoValue(out, "name"), ID: infoValue(out, "UUID"), OS: guessOS(infoValue(out, "ostype")),
		VBoxType: infoValue(out, "ostype"), CPUs: cpus, MemoryMB: mem, Adopted: true}, nil
}

// GuestIP : adresse IPv4 annoncée par les Guest Additions de la VM (vide si inconnue).
func (v *VBox) GuestIP(s VMSpec) string {
	out, err := runQuiet(v.R, v.Bin, "guestproperty", "get", v.ref(s), "/VirtualBox/GuestInfo/Net/0/V4/IP")
	if err != nil || !strings.HasPrefix(strings.TrimSpace(out), "Value:") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "Value:"))
}
