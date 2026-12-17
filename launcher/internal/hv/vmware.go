package hv

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"vmfactory/launcher/internal/plan"
)

type VMware struct {
	R         Runner
	Vmrun     string
	Vdisk     string
	WriteFile func(path string, data []byte) error // injectable pour les tests
	Inventory string                               // bibliothèque de Workstation (vide = emplacement standard)
	Pending   string                               // VM supprimées dont l'entrée de bibliothèque reste à retirer (voir Housekeep)
	Prefs     string                               // préférences de Workstation (vide = emplacement standard)
}

// WorkstationRunning indique si l'interface de VMware Workstation est ouverte (remplaçable dans les tests).
var WorkstationRunning = func() bool {
	if runtime.GOOS == "windows" {
		out, _ := exec.Command("tasklist", "/FI", "IMAGENAME eq vmware.exe", "/NH").Output()
		return strings.Contains(strings.ToLower(string(out)), "vmware.exe")
	}
	return exec.Command("pgrep", "-x", "vmware").Run() == nil
}

// forgetLater mémorise une VM à retirer de la bibliothèque, puis tente le nettoyage tout de suite.
func (v *VMware) forgetLater(vmx string) {
	if v.Pending == "" {
		_, _ = v.forgetInventory(vmx)
		return
	}
	if f, err := os.OpenFile(v.Pending, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(f, vmx)
		f.Close()
	}
	v.Housekeep()
}

// Housekeep nettoie la bibliothèque des VM supprimées, seulement quand Workstation est fermé :
// ouvert, il garde sa bibliothèque en mémoire et la réécrit en quittant. Appelé à chaque actualisation
// de la page du lanceur. Une VM ne quitte la liste d'attente que lorsqu'on la trouve déjà absente
// (Workstation a pu réécrire la bibliothèque en se fermant juste après un nettoyage).
func (v *VMware) Housekeep() {
	if v.Pending == "" {
		return
	}
	v.applySegments()
	data, err := os.ReadFile(v.Pending)
	if err != nil || len(strings.TrimSpace(string(data))) == 0 || WorkstationRunning() {
		return
	}
	var still []string
	seen := map[string]bool{}
	for _, vmx := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if vmx = strings.TrimSpace(vmx); vmx == "" || seen[vmx] {
			continue
		}
		seen[vmx] = true
		if removed, err := v.forgetInventory(vmx); removed || err != nil {
			still = append(still, vmx) // à revérifier au prochain passage
		}
	}
	if len(still) == 0 {
		_ = os.Remove(v.Pending)
		return
	}
	_ = os.WriteFile(v.Pending, []byte(strings.Join(still, "\n")+"\n"), 0o644)
}

// inventoryPath : fichier de la bibliothèque de VMware Workstation (liste de gauche de l'interface).
func (v *VMware) inventoryPath() string {
	if v.Inventory != "" {
		return v.Inventory
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("APPDATA"), "VMware", "inventory.vmls")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".vmware", "inventory.vmls")
}

// forgetInventory retire de la bibliothèque de Workstation les entrées qui pointent vers vmx.
// « vmrun deleteVM » efface les fichiers mais laisse l'entrée (grisée, « fichier introuvable »).
// Nettoyage prudent : seules les lignes de ces entrées sont retirées, une copie .bak est gardée.
func (v *VMware) forgetInventory(vmx string) (bool, error) {
	path := v.inventoryPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return false, nil // pas de bibliothèque : rien à faire
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	// 1) préfixes des entrées concernées : vmlistN (config = chemin) et indexN (id = chemin)
	drop := map[string]bool{}
	for _, l := range lines {
		k, val, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		val = strings.Trim(strings.TrimSpace(val), `"`)
		if (strings.HasSuffix(k, ".config") || strings.HasSuffix(k, ".id")) && samePath(val, vmx) {
			drop[strings.SplitN(k, ".", 2)[0]+"."] = true
		}
	}
	if len(drop) == 0 {
		return false, nil
	}
	// 2) on garde toutes les autres lignes
	var keep []string
	for _, l := range lines {
		k := strings.TrimSpace(l)
		skip := false
		for p := range drop {
			if strings.HasPrefix(k, p) {
				skip = true
			}
		}
		if !skip {
			keep = append(keep, l)
		}
	}
	_ = os.WriteFile(path+".bak", data, 0o644)
	nl := "\n"
	if strings.Contains(string(data), "\r\n") {
		nl = "\r\n"
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(keep, nl)), 0o644); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

func (v *VMware) Name() string { return "vmware" }

func (v *VMware) Available() (string, error) {
	if v.Vmrun != "" && v.Vdisk != "" {
		return v.Vmrun, nil
	}
	var dirs []string
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
		for _, pf := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
			dirs = append(dirs, filepath.Join(pf, "VMware", "VMware Workstation"), filepath.Join(pf, "VMware", "VMware Player"))
		}
	} else {
		dirs = []string{"/usr/bin", "/usr/local/bin"}
	}
	find := func(name string) string {
		var c []string
		for _, d := range dirs {
			c = append(c, filepath.Join(d, name+exe))
		}
		return lookPathOr(name, c...)
	}
	v.Vmrun, v.Vdisk = find("vmrun"), find("vmware-vdiskmanager")
	if v.Vmrun == "" || v.Vdisk == "" {
		return "", fmt.Errorf("VMware Workstation introuvable (vmrun / vmware-vdiskmanager). Installez VMware Workstation Pro")
	}
	return v.Vmrun, nil
}

// toolsISO : ISO des VMware Tools pour Windows fournie avec Workstation (vide si introuvable ou autre système).
func (v *VMware) toolsISO(s VMSpec) string {
	if s.OS != "windows" {
		return ""
	}
	var c []string
	if v.Vmrun != "" {
		c = append(c, filepath.Join(filepath.Dir(v.Vmrun), "windows.iso"))
	}
	return ToolsISO(append(c, "/usr/lib/vmware/isoimages/windows.iso")...)
}

// pvnID : identifiant d'un "segment LAN" VMware (réseau privé sans configuration administrateur).
// Dérivé du nom pour que toutes les VM d'un même labo partagent le même réseau.
func pvnID(name string) string {
	h := sha256.Sum256([]byte(name))
	b := h[:16]
	var parts []string
	for _, x := range b {
		parts = append(parts, fmt.Sprintf("%02x", x))
	}
	return strings.Join(parts[:8], " ") + "-" + strings.Join(parts[8:], " ")
}

// vmx génère le fichier de description de la VM.
func (v *VMware) vmx(s VMSpec) string {
	var b strings.Builder
	// pas de %q : le format .vmx ne connaît pas les échappements Go (les \ des chemins Windows restent tels quels)
	w := func(k, val string) { fmt.Fprintf(&b, "%s = \"%s\"\n", k, val) }
	w(".encoding", "UTF-8")
	w("config.version", "8")
	w("virtualHW.version", "19")
	w("displayName", s.Name)
	w("guestOS", s.VMwareOS)
	w("firmware", "bios")
	w("memsize", fmt.Sprint(s.MemoryMB))
	w("numvcpus", fmt.Sprint(s.CPUs))
	w("uuid.action", "keep") // évite la question "déplacée ou copiée ?" au premier démarrage
	w("pciBridge0.present", "TRUE")
	w("pciBridge4.present", "TRUE")
	w("pciBridge4.virtualDev", "pcieRootPort")
	w("pciBridge4.functions", "8")
	w("hpet0.present", "TRUE")
	w("sata0.present", "TRUE")
	w("sata0:0.present", "TRUE")
	w("sata0:0.fileName", "disk.vmdk")
	w("sata0:1.present", "TRUE")
	w("sata0:1.deviceType", "cdrom-image")
	w("sata0:1.fileName", "cfg.iso") // copié dans le dossier de la VM par Create
	w("sata0:1.startConnected", "TRUE")
	if iso := v.toolsISO(s); iso != "" { // VMware Tools : installés au premier démarrage (fonctionnalité guest-tools)
		w("sata0:2.present", "TRUE")
		w("sata0:2.deviceType", "cdrom-image")
		w("sata0:2.fileName", iso)
		w("sata0:2.startConnected", "TRUE")
	}
	w("usb.present", "TRUE")
	w("ehci.present", "TRUE")
	w("sound.present", "FALSE")
	w("floppy0.present", "FALSE")
	w("mks.enable3d", "FALSE")
	w("tools.syncTime", "FALSE")
	w("bios.bootDelay", "1000")
	if p := s.SerialPath(); p != "" { // port série COM1 de la VM -> fichier de l'hôte (suivi Windows, réponses de l'agent pfSense)
		w("serial0.present", "TRUE")
		w("serial0.fileType", "file")
		w("serial0.fileName", p)
		// Sans cette réponse, Workstation demande à chaque mise sous tension si le fichier existant doit être remplacé
		// ou complété (fenêtre bloquante) : on complète, les messages déjà lus par le lanceur ne gênent pas.
		w("answer.msg.serial.file.open", "Append")
	}
	for i, n := range s.NICs {
		p := fmt.Sprintf("ethernet%d.", i)
		w(p+"present", "TRUE")
		w(p+"virtualDev", s.NICModel) // e1000 : même nom d'interface (em0...) que lors de la construction du template
		w(p+"addressType", "generated")
		w(p+"startConnected", "TRUE")
		switch n.Kind {
		case "nat":
			w(p+"connectionType", "nat")
		case "bridged": // pont automatique de VMware (vmnet0) sur la carte réseau active du PC
			w(p+"connectionType", "bridged")
		case "internal":
			w(p+"connectionType", "pvn")
			w(p+"pvnID", pvnID(n.InternalName))
		}
	}
	return b.String()
}

func (v *VMware) Create(s VMSpec) error {
	if _, err := v.Available(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	// Disque : copie "à plat" (type 0 = fichier unique extensible) depuis le vmdk compressé du template
	if _, err := runProgress(v.R, s.Progress, v.Vdisk, "-r", s.TemplateDisk, "-t", "0", filepath.Join(s.Dir, "disk.vmdk")); err != nil {
		return err
	}
	if s.DiskGB > 0 { // disque plus grand que celui du template
		if _, err := v.R.Run(v.Vdisk, "-x", fmt.Sprintf("%dGB", s.DiskGB), filepath.Join(s.Dir, "disk.vmdk")); err != nil {
			return err
		}
	}
	if data, err := os.ReadFile(s.ConfigISO); err == nil { // la VM reste autonome (déplaçable)
		if err := os.WriteFile(filepath.Join(s.Dir, "cfg.iso"), data, 0o644); err != nil {
			return err
		}
	}
	wf := v.WriteFile
	if wf == nil {
		wf = func(p string, d []byte) error { return os.WriteFile(p, d, 0o644) }
	}
	if err := wf(v.vmxPath(s), []byte(v.vmx(s))); err != nil {
		return err
	}
	v.registerSegments(s.NICs)
	return nil
}

// Segments LAN : une VM se connecte au segment dont l'identifiant (pvnID) est écrit dans son .vmx, mais Workstation
// n'affiche dans les paramètres de la carte que les segments déclarés dans ses préférences (sinon : ligne vide, alors
// que le réseau fonctionne). On déclare donc chaque segment du labo, sous le nom du réseau interne. Workstation ouvert
// garde ses préférences en mémoire et les réécrit en quittant : l'ajout attend sa fermeture (comme la bibliothèque).

func (v *VMware) segmentsPending() string {
	if v.Pending == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(v.Pending), "vmware-segments-pending.txt")
}

func (v *VMware) prefsPath() string {
	if v.Prefs != "" {
		return v.Prefs
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("APPDATA"), "VMware", "preferences.ini")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".vmware", "preferences")
}

func (v *VMware) registerSegments(nics []plan.NIC) {
	var lines []string
	prefs, _ := os.ReadFile(v.prefsPath())
	for _, n := range nics {
		if n.Kind == "internal" && n.InternalName != "" {
			// nom affiché dans Workstation : celui du réseau (lan_server), l'identifiant reste propre au labo
			seg := [2]string{segName(n), pvnID(n.InternalName)}
			// déjà déclaré dans Workstation (VM suivantes sur le réseau de pfSense) : rien à attendre, pas d'avertissement
			if _, changed := addNamedPVNs(string(prefs), [][2]string{seg}); !changed {
				continue
			}
			lines = append(lines, seg[0]+"\t"+seg[1])
		}
	}
	f := v.segmentsPending()
	if len(lines) == 0 || f == "" {
		return
	}
	if h, err := os.OpenFile(f, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(h, strings.Join(lines, "\n"))
		h.Close()
	}
	v.applySegments()
}

// WorkstationStatus : Workstation ouvert ? segments LAN en attente de sa fermeture ? (affiché par l'interface du lanceur)
func (v *VMware) WorkstationStatus() map[string]bool {
	pending := false
	if f := v.segmentsPending(); f != "" {
		if data, err := os.ReadFile(f); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			pending = true
		}
	}
	inv := false // VM supprimées dont l'entrée reste dans la liste de Workstation tant qu'il est ouvert
	if v.Pending != "" {
		if data, err := os.ReadFile(v.Pending); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			inv = true
		}
	}
	return map[string]bool{"running": WorkstationRunning(), "segments_pending": pending, "inventory_pending": inv}
}

// applySegments déclare les segments en attente, seulement si Workstation est fermé.
func (v *VMware) applySegments() {
	f := v.segmentsPending()
	if f == "" {
		return
	}
	data, err := os.ReadFile(f)
	if err != nil || len(strings.TrimSpace(string(data))) == 0 || WorkstationRunning() {
		return
	}
	var segs [][2]string
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if name, id, ok := strings.Cut(strings.TrimSpace(l), "\t"); ok {
			segs = append(segs, [2]string{name, id})
		}
	}
	path := v.prefsPath()
	old, _ := os.ReadFile(path)
	if out, changed := addNamedPVNs(string(old), segs); changed {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return
		}
		if len(old) > 0 {
			_ = os.WriteFile(path+".bak", old, 0o644)
		}
		if os.WriteFile(path, []byte(out), 0o644) != nil {
			return
		}
	}
	_ = os.Remove(f)
}

// segName : nom du segment LAN affiché dans Workstation (le nom du réseau, sans l'identifiant du labo).
func segName(n plan.NIC) string {
	if n.Net != "" {
		return n.Net
	}
	return n.InternalName
}

// addNamedPVNs ajoute aux préférences de Workstation les segments absents (repérés par leur identifiant).
func addNamedPVNs(prefs string, segs [][2]string) (string, bool) {
	eol := "\n"
	if strings.Contains(prefs, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(prefs, "\r\n", "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		lines = []string{`.encoding = "UTF-8"`}
	}
	count, countLine := 0, -1
	have := map[string]bool{}
	names := map[string]int{} // segment -> n° de la ligne « .name » (pour renommer les anciens noms « vmf-<labo>-<réseau> »)
	nameLine, idOf := map[string]int{}, map[string]string{}
	for i, l := range lines {
		k, val, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		k, val = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(val), `"`)
		if k == "pref.namedPVNs.count" {
			count, _ = strconv.Atoi(val)
			countLine = i
		} else if strings.HasPrefix(k, "pref.namedPVNs") && strings.HasSuffix(k, ".pvnID") {
			have[strings.ToLower(val)] = true
			idOf[strings.TrimSuffix(k, ".pvnID")] = strings.ToLower(val)
		} else if strings.HasPrefix(k, "pref.namedPVNs") && strings.HasSuffix(k, ".name") {
			nameLine[strings.TrimSuffix(k, ".name")] = i
		}
	}
	for pre, id := range idOf {
		if i, ok := nameLine[pre]; ok {
			names[id] = i
		}
	}
	changed := false
	for _, sg := range segs {
		if have[strings.ToLower(sg[1])] {
			// déjà déclaré sous l'ancien nom (vmf-<labo>-<réseau>) : on le renomme
			if i, ok := names[strings.ToLower(sg[1])]; ok {
				k, val, _ := strings.Cut(lines[i], "=")
				if old := strings.Trim(strings.TrimSpace(val), `"`); old != sg[0] && strings.HasPrefix(old, "vmf-") {
					lines[i] = strings.TrimSpace(k) + ` = "` + sg[0] + `"`
					changed = true
				}
			}
			continue
		}
		have[strings.ToLower(sg[1])] = true
		lines = append(lines, fmt.Sprintf(`pref.namedPVNs%d.name = "%s"`, count, sg[0]), fmt.Sprintf(`pref.namedPVNs%d.pvnID = "%s"`, count, sg[1]))
		count++
		changed = true
	}
	if !changed {
		return prefs, false
	}
	cl := fmt.Sprintf(`pref.namedPVNs.count = "%d"`, count)
	if countLine >= 0 {
		lines[countLine] = cl
	} else {
		lines = append(lines, cl)
	}
	return strings.Join(lines, eol) + eol, true
}

// SetConfigISO remplace le CD de configuration (cfg.iso dans le dossier de la VM). VMware ne permet pas de changer
// un CD en ligne de commande VM allumée : la VM doit être éteinte, le CD est lu au démarrage suivant.
func (v *VMware) SetConfigISO(s VMSpec, iso string) error {
	if v.State(s) == StateRunning {
		return fmt.Errorf("%s doit être éteinte pour recevoir la modification (VMware)", s.Name)
	}
	data, err := os.ReadFile(iso)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.Dir, "cfg.iso"), data, 0o644)
}

func (v *VMware) LiveMedia() bool { return false }

func (v *VMware) vmxPath(s VMSpec) string { return filepath.Join(s.Dir, s.Name+".vmx") }

// Show : avec VMware la fenêtre est ouverte dès le démarrage, il n'y a rien à faire.
func (v *VMware) Show(s VMSpec) error { return nil }

func (v *VMware) Start(s VMSpec, headless bool) error {
	if s.SerialPath() != "" { // VM créée avant la réponse automatique au port série : on l'ajoute (VM éteinte)
		ensureVMXKey(v.vmxPath(s), "answer.msg.serial.file.open", "Append")
	}
	mode := "gui"
	if headless {
		mode = "nogui"
	}
	_, err := v.R.Run(v.Vmrun, "-T", "ws", "start", v.vmxPath(s), mode)
	return err
}

// ensureVMXKey ajoute une ligne au .vmx si la clé n'y est pas (fichier absent ou illisible : rien).
func ensureVMXKey(path, key, value string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, l := range strings.Split(string(b), "\n") {
		if k, _, ok := strings.Cut(l, "="); ok && strings.EqualFold(strings.TrimSpace(k), key) {
			return
		}
	}
	eol := "\n"
	if strings.Contains(string(b), "\r\n") {
		eol = "\r\n"
	}
	s := string(b)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += eol
	}
	_ = os.WriteFile(path, []byte(s+fmt.Sprintf("%s = %q", key, value)+eol), 0o644)
}

// Stop demande un arrêt propre (« soft », via les outils invités) et force l'extinction s'il échoue.
func (v *VMware) Stop(s VMSpec) error {
	if v.State(s) != StateRunning {
		return nil
	}
	if _, err := v.R.Run(v.Vmrun, "-T", "ws", "stop", v.vmxPath(s), "soft"); err == nil {
		return nil
	}
	_, err := v.R.Run(v.Vmrun, "-T", "ws", "stop", v.vmxPath(s), "hard")
	return err
}

// Reconfigure modifie le .vmx (numvcpus, memsize) et agrandit le disque avec vmware-vdiskmanager.
func (v *VMware) Reconfigure(s VMSpec, cpus, memMB, diskGB int) error {
	if cpus > 0 || memMB > 0 {
		b, err := os.ReadFile(v.vmxPath(s))
		if err != nil {
			return err
		}
		set := map[string]string{}
		if cpus > 0 {
			set["numvcpus"] = fmt.Sprint(cpus)
		}
		if memMB > 0 {
			set["memsize"] = fmt.Sprint(memMB)
		}
		var out []string
		for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			k, _, ok := strings.Cut(line, "=")
			if ok {
				if val, hit := set[strings.TrimSpace(k)]; hit {
					line = fmt.Sprintf("%s = \"%s\"", strings.TrimSpace(k), val)
					delete(set, strings.TrimSpace(k))
				}
			}
			out = append(out, line)
		}
		for k, val := range set { // clé absente du fichier
			out = append(out, fmt.Sprintf("%s = \"%s\"", k, val))
		}
		wf := v.WriteFile
		if wf == nil {
			wf = func(p string, d []byte) error { return os.WriteFile(p, d, 0o644) }
		}
		if err := wf(v.vmxPath(s), []byte(strings.Join(out, "\n"))); err != nil {
			return err
		}
	}
	if diskGB > 0 {
		_, err := v.R.Run(v.Vdisk, "-x", fmt.Sprintf("%dGB", diskGB), filepath.Join(s.Dir, "disk.vmdk"))
		return err
	}
	return nil
}

// WANAddr : adresse obtenue par la carte NAT (ethernet0), lue dans les baux du serveur DHCP de VMware (vmnet8).
// Utile pour pfSense, qui n'a pas les outils VMware. Vide si inconnue.
func (v *VMware) WANAddr(s VMSpec) string {
	b, err := os.ReadFile(v.vmxPath(s))
	if err != nil {
		return ""
	}
	mac := ""
	for _, line := range strings.Split(string(b), "\n") {
		k, val, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(k) == "ethernet0.generatedAddress" {
			mac = strings.ToLower(strings.Trim(strings.TrimSpace(val), `"`))
		}
	}
	if mac == "" {
		return ""
	}
	paths := []string{"/etc/vmware/vmnet8/dhcpd/dhcpd.leases"}
	if runtime.GOOS == "windows" {
		paths = []string{filepath.Join(os.Getenv("ProgramData"), "VMware", "vmnetdhcp.leases")}
	}
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			if ip := leaseFor(string(data), mac); ip != "" {
				return ip
			}
		}
	}
	return ""
}

// leaseFor renvoie la dernière adresse attribuée à mac dans un fichier de baux ISC dhcpd.
func leaseFor(leases, mac string) string {
	ip := ""
	for _, block := range strings.Split(leases, "lease ")[1:] {
		end := strings.Index(block, "}")
		if end < 0 {
			continue
		}
		head, body := strings.Fields(block)[0], strings.ToLower(block[:end])
		if strings.Contains(body, "hardware ethernet "+mac) {
			ip = head
		}
	}
	return ip
}

// State : la VM existe-t-elle (fichier .vmx) et figure-t-elle dans la liste des VM en marche ?
func (v *VMware) State(s VMSpec) string {
	vmx := v.vmxPath(s)
	if _, err := os.Stat(vmx); err != nil {
		return StateMissing
	}
	out, err := runQuiet(v.R, v.Vmrun, "-T", "ws", "list")
	if err != nil {
		return StateOff
	}
	for _, line := range strings.Split(out, "\n") {
		if samePath(strings.TrimSpace(line), vmx) {
			return StateRunning
		}
	}
	return StateOff
}

func (v *VMware) Destroy(s VMSpec) error {
	_, _ = v.R.Run(v.Vmrun, "-T", "ws", "stop", v.vmxPath(s), "hard") // suppression : arrêt immédiat
	if _, err := os.Stat(v.vmxPath(s)); os.IsNotExist(err) {
		v.forgetLater(v.vmxPath(s))
		return nil // jamais créée, ou déjà supprimée
	}
	var err error
	for i := 0; i < 5; i++ { // VMware libère les fichiers quelques secondes après l'arrêt
		if _, err = v.R.Run(v.Vmrun, "-T", "ws", "deleteVM", v.vmxPath(s)); err == nil {
			break
		}
		Sleep(2 * time.Second)
	}
	v.forgetLater(v.vmxPath(s)) // retirer aussi l'entrée de la bibliothèque de Workstation
	return err
}

// Others : VM VMware qui ne viennent pas de VM Factory : celles de la bibliothèque de Workstation (allumées ou non)
// et celles en marche (vmrun list). Lecture seule.
func (v *VMware) Others(known map[string]bool) []OtherVM {
	out := []OtherVM{}
	running := map[string]bool{}
	if list, err := runQuiet(v.R, v.Vmrun, "-T", "ws", "list"); err == nil {
		for _, l := range strings.Split(list, "\n") {
			if l = strings.TrimSpace(l); strings.HasSuffix(strings.ToLower(l), ".vmx") {
				running[strings.ToLower(filepath.Clean(l))] = true
			}
		}
	}
	paths := map[string]string{} // clé normalisée -> chemin
	for k := range running {
		paths[k] = k
	}
	if b, err := os.ReadFile(v.inventoryPath()); err == nil {
		for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			k, val, ok := strings.Cut(l, "=")
			if !ok || !strings.HasPrefix(strings.TrimSpace(k), "vmlist") || !strings.HasSuffix(strings.TrimSpace(k), ".config") {
				continue
			}
			p := strings.Trim(strings.TrimSpace(val), `"`)
			if strings.HasSuffix(strings.ToLower(p), ".vmx") {
				paths[strings.ToLower(filepath.Clean(p))] = p
			}
		}
	}
	for k, p := range paths {
		if known[k] {
			continue
		}
		if _, err := os.Stat(p); err != nil && !running[k] {
			continue // entrée périmée de la bibliothèque
		}
		st := StateOff
		if running[k] {
			st = StateRunning
		}
		out = append(out, OtherVM{ID: p, Name: strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)), State: st})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// OtherSpec : description d'une VM hors VM Factory, d'après son .vmx.
func (v *VMware) OtherSpec(vmx string) (VMSpec, error) {
	b, err := os.ReadFile(vmx)
	if err != nil {
		return VMSpec{}, fmt.Errorf("VM introuvable : %v", err)
	}
	val := func(key string) string {
		for _, l := range strings.Split(string(b), "\n") {
			if k, x, ok := strings.Cut(l, "="); ok && strings.TrimSpace(k) == key {
				return strings.Trim(strings.TrimSpace(x), `"`)
			}
		}
		return ""
	}
	cpus, _ := strconv.Atoi(val("numvcpus"))
	mem, _ := strconv.Atoi(val("memsize"))
	return VMSpec{Name: strings.TrimSuffix(filepath.Base(vmx), filepath.Ext(vmx)), Dir: filepath.Dir(vmx), ID: vmx,
		OS: guessOS(val("guestOS")), VMwareOS: val("guestOS"), CPUs: cpus, MemoryMB: mem, Adopted: true}, nil
}

// VMXPath : chemin du .vmx d'une VM de VM Factory (pour la reconnaître dans la liste de vmrun).
func (v *VMware) VMXPath(s VMSpec) string { return v.vmxPath(s) }
