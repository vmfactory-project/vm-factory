package deploy

// Version 2 : un « environnement » par hyperviseur (env-virtualbox, env-vmware) au lieu de laboratoires séparés.
// Il contient au plus un pfSense (et son plan d'adressage) et des VM ajoutées une à une, ou plusieurs à la fois.
// Le format du CD de configuration (lab.json / lab.env) ne change pas : les agents des VM sont les mêmes.

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/plan"
)

var (
	stateMu sync.Mutex // lecture-modification-écriture des state.json
	addMu   sync.Mutex // une seule création de VM à la fois (sinon deux VM pourraient recevoir la même IP)
)

// EnvName : nom (et dossier) de l'environnement d'un hyperviseur.
func EnvName(hypervisor string) string { return plan.EnvPrefix + hypervisor }

// AddRequest : VM à ajouter à l'environnement d'un hyperviseur.
type AddRequest struct {
	Hypervisor string            `json:"hypervisor"`
	VMs        []model.VMRequest `json:"vms"`
	Subnets    []model.Subnet    `json:"subnets,omitempty"` // plan d'adressage : pris en compte à l'installation de pfSense
	AdminPass  string            `json:"admin_password,omitempty"`
	// KeepCached : modèles pour lesquels l'utilisateur garde la version déjà sur son PC au lieu de télécharger la nouvelle
	// (réseau saturé). Hors ligne, c'est automatique.
	KeepCached []string `json:"keep_cached,omitempty"`
	// Recreate : remplacer cette VM par une nouvelle, avec la dernière version de son image et les mêmes réglages
	Recreate string `json:"recreate,omitempty"`
}

// updateState charge l'état (ou en crée un vide), applique fn et l'enregistre, sous verrou.
func (e *Env) updateState(name, hypervisor string, fn func(st *State) error) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := e.LoadState(name)
	if err != nil {
		st = &State{Request: model.LabRequest{Name: name, Hypervisor: hypervisor}}
	}
	if err := fn(st); err != nil {
		return err
	}
	if len(st.Specs) == 0 && st.Router == "" {
		return os.RemoveAll(e.labDir(name)) // plus aucune VM : environnement vide
	}
	return e.saveState(name, st)
}

func (e *Env) loadEnv(hypervisor string) *State {
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := e.LoadState(EnvName(hypervisor))
	if err != nil {
		return &State{Request: model.LabRequest{Name: EnvName(hypervisor), Hypervisor: hypervisor}}
	}
	return st
}

// AddVMs crée et démarre de nouvelles VM dans l'environnement (pfSense en premier s'il en fait partie).
func (e *Env) AddVMs(ar AddRequest) error {
	addMu.Lock()
	defer addMu.Unlock()
	name := EnvName(ar.Hypervisor)
	drv, err := e.Driver(ar.Hypervisor)
	if err != nil {
		return err
	}
	if _, err := drv.Available(); err != nil {
		return err
	}
	cur := e.loadEnv(ar.Hypervisor)
	var old *hv.VMSpec
	if ar.Recreate != "" { // mise à jour d'une VM : mêmes réglages, nouvelle image ; l'ancienne n'est supprimée qu'au dernier moment
		for i, r := range cur.Request.VMs {
			if strings.EqualFold(r.Name, ar.Recreate) && i < len(cur.Specs) {
				if strings.EqualFold(r.Name, cur.Router) || r.Template == "" {
					return fmt.Errorf("%s ne peut pas être mise à jour ainsi (pfSense ou VM adoptée)", r.Name)
				}
				r.Password = ""
				r.Features = e.keepAvailableFeatures(r)
				ar.VMs = []model.VMRequest{r}
				s := cur.Specs[i]
				old = &s
				cur.Request.VMs = append(append([]model.VMRequest(nil), cur.Request.VMs[:i]...), cur.Request.VMs[i+1:]...)
				break
			}
		}
		if old == nil {
			return fmt.Errorf("VM %q introuvable", ar.Recreate)
		}
	}
	req := model.LabRequest{Name: name, Hypervisor: ar.Hypervisor, Subnets: cur.Request.Subnets,
		VMs: ar.VMs, AdminPass: ar.AdminPass, RouterExists: cur.Router != "",
		// noms de réseaux lisibles pour un environnement neuf ; un environnement existant garde les siens
		ShortNets: cur.Request.ShortNets || (len(cur.Specs) == 0 && cur.Router == "")}
	if cur.Router == "" && len(ar.Subnets) > 0 {
		req.Subnets = ar.Subnets // installation de pfSense : plan d'adressage choisi par l'utilisateur
	}
	for _, v := range cur.Request.VMs {
		req.Reserved = append(req.Reserved, model.Reservation{Name: v.Name, Subnet: v.Subnet, IP: v.IP})
	}
	e.logf("Préparation des fichiers de configuration…")
	lab, err := plan.Resolve(e.CurrentCatalog(), req, e.fetchFile)
	if err != nil {
		return err
	}
	if err := e.checkSpace(lab.VMs); err != nil {
		return err
	}
	var memMB int64
	for _, v := range lab.VMs {
		memMB += int64(v.MemMB)
	}
	if err := checkMemory(memMB, map[bool]string{true: "cette VM demande", false: "ces VM demandent"}[len(lab.VMs) == 1]); err != nil {
		return err
	}
	// Version de l'image : la dernière, sauf si l'utilisateur garde celle de son PC (ou si le serveur est injoignable)
	keep := map[string]bool{}
	for _, id := range ar.KeepCached {
		keep[id] = true
	}
	for _, v := range lab.VMs {
		if _, err := os.Stat(e.cachePath(v.Tmpl)); err == nil || (!keep[v.Tmpl.ID] && !e.Offline()) {
			continue
		}
		if vs := e.cachedVersions(v.Tmpl.ID); len(vs) > 0 {
			e.logf("%s : version %s déjà sur ce PC utilisée (nouvelle version %s non téléchargée)", v.Tmpl.Name, vs[0], v.Tmpl.Version)
			v.Tmpl.Version = vs[0]
			v.Tmpl.Disk.SHA256 = "" // déjà vérifiée lors de son téléchargement
		} else if e.Offline() {
			return fmt.Errorf("serveur injoignable et aucune image « %s » sur ce PC : copiez-la depuis un autre PC (« Copier une image sur un autre PC »), ou attendez que le dossier d'images soit de nouveau servi", v.Tmpl.Name)
		}
	}
	if err := e.downloadTemplates(lab.VMs); err != nil {
		if e.Offline() {
			return fmt.Errorf("serveur injoignable : %w", err)
		}
		return err
	}
	if old != nil { // nouvelle image prête : on remplace l'ancienne VM
		e.logf("Suppression de l'ancienne version de %s…", ar.Recreate)
		if err := e.VMAction(ar.Hypervisor, ar.Recreate, "destroy"); err != nil {
			return err
		}
	}
	ordered := append([]*plan.VM(nil), lab.VMs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Tmpl.Role == "router" && ordered[j].Tmpl.Role != "router" })
	dir := e.labDir(name)
	var created []hv.VMSpec
	var createErr error
	defer unmarkCreating()
	// « Tout arrêter » (bouton d'arrêt du lanceur pendant une création) : les VM de ce lot sont supprimées, avec leurs
	// fichiers, pour ne laisser aucune trace d'une création interrompue. Les VM créées avant ce lot ne sont pas touchées.
	var batch []string
	stopped := func() error {
		cleaning.Add(1)
		defer cleaning.Add(-1)
		e.logf("Arrêt demandé : suppression des VM en cours de création…")
		for _, n := range batch {
			if err := e.VMAction(ar.Hypervisor, n, "destroy"); err != nil {
				e.logf("  %s : %v", n, err)
			}
		}
		return ErrStopped
	}
	for _, v := range ordered {
		if e.aborted() {
			return stopped()
		}
		spec, err := e.prepareVM(dir, lab, v)
		if err != nil {
			return err
		}
		e.logf("Création de la VM %s…", v.Name)
		r := v.Req
		r.IP = v.IP                      // l'adresse attribuée est réservée pour la suite
		r.User, r.Password = v.Login, "" // compte enregistré pour l'affichage ; le mot de passe, jamais
		// l'état est écrit AVANT la création : une création qui échoue reste visible, et supprimable
		if err := e.updateState(name, ar.Hypervisor, func(st *State) error {
			st.Request.Subnets = lab.Subnets
			st.Request.ShortNets = req.ShortNets
			st.Specs = append(st.Specs, spec)
			st.Request.VMs = append(st.Request.VMs, r)
			if v.Tmpl.Role == "router" {
				st.Router = v.Name
			}
			return nil
		}); err != nil {
			return err
		}
		batch = append(batch, v.Name)
		markCreating(spec.Name)
		if e.Progress != nil { // avancement de la copie du disque (long pour Windows : plusieurs Go)
			label := "Copie du disque de " + v.Name
			spec.Progress = func(p int) { e.Progress(label, int64(p), 100) }
		}
		if err := drv.Create(spec); err != nil {
			// Les VM déjà créées de ce lot démarrent quand même : seule celle-ci est à supprimer puis recréer
			createErr = fmt.Errorf("création de %s : %w (supprimez-la depuis la liste, puis recréez-la)", v.Name, err)
			break
		}
		if d, ok := drv.(interface{ IDOf(hv.VMSpec) string }); ok { // UUID : la VM reste reconnue si l'utilisateur la renomme
			if id := d.IDOf(spec); id != "" {
				spec.ID = id
				e.setSpecID(ar.Hypervisor, spec.Name, id)
			}
		}
		created = append(created, spec)
	}
	// Un démarrage raté ne doit pas empêcher les suivants : la VM reste créée, « Démarrer » dans la liste.
	var failed []string
	if e.aborted() {
		return stopped()
	}
	for _, s := range created {
		if e.aborted() {
			return stopped()
		}
		e.logf("Démarrage de %s…", s.Name)
		err := e.startVM(drv, s, true)
		unmarkCreating(s.Name)
		if err != nil {
			e.logf("Démarrage de %s impossible : %v", s.Name, err)
			failed = append(failed, s.Name)
		}
	}
	if e.aborted() {
		return stopped()
	}
	if createErr != nil {
		return createErr
	}
	if len(failed) > 0 {
		return fmt.Errorf("VM créées, mais impossible de démarrer : %s. Utilisez « Démarrer » dans la liste", strings.Join(failed, ", "))
	}
	return nil
}

// VM en cours de création (inscrites dans l'hyperviseur mais pas encore prêtes) : affichées « en cours de création ».
var (
	creatingMu  sync.Mutex
	creatingVMs = map[string]bool{}
)

func markCreating(n string) { creatingMu.Lock(); creatingVMs[n] = true; creatingMu.Unlock() }
func isCreating(n string) bool {
	creatingMu.Lock()
	defer creatingMu.Unlock()
	return creatingVMs[n]
}

// unmarkCreating(nom) retire une VM ; sans argument, les retire toutes (fin de la création, réussie ou non).
func unmarkCreating(names ...string) {
	creatingMu.Lock()
	defer creatingMu.Unlock()
	if len(names) == 0 {
		creatingVMs = map[string]bool{}
	}
	for _, n := range names {
		delete(creatingVMs, n)
	}
}

// VMAction : start | stop | restart | show | destroy | forget sur une VM de l'environnement.
// forget : VM adoptée par erreur, retirée de VM Factory sans être touchée (elle redevient une « autre VM »).
func (e *Env) VMAction(hypervisor, vmName, action string) error {
	drv, err := e.Driver(hypervisor)
	if err != nil {
		return err
	}
	st := e.loadEnv(hypervisor)
	idx := -1
	for i, r := range st.Request.VMs {
		if strings.EqualFold(r.Name, vmName) && i < len(st.Specs) {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("VM %q introuvable", vmName)
	}
	spec := st.Specs[idx]
	switch action {
	case "start":
		if drv.State(spec) != hv.StateRunning {
			if err := checkMemory(int64(spec.MemoryMB), "cette VM demande"); err != nil {
				return err
			}
		}
		return e.startVM(drv, spec, false)
	case "stop":
		e.Mon.forget(spec.Name)
		return drv.Stop(spec)
	case "restart":
		e.Mon.forget(spec.Name)
		if err := drv.Stop(spec); err != nil {
			return err
		}
		return e.startVM(drv, spec, false)
	case "show": // fenêtre d'une VM démarrée sans fenêtre (VirtualBox)
		return drv.Show(spec)
	case "forget":
		if !spec.Adopted {
			return fmt.Errorf("%s a été créée par VM Factory : seules les VM adoptées peuvent être retirées sans être supprimées", vmName)
		}
		e.Mon.forget(spec.Name)
		e.logf("%s n'est plus gérée par VM Factory (la VM n'est pas modifiée)", vmName)
		return e.forgetVM(hypervisor, vmName)
	case "destroy":
		e.Mon.forget(spec.Name)
		if spec.StatusFile != "" {
			defer os.Remove(spec.StatusFile)
		}
		e.logf("Suppression de %s…", spec.Name)
		if err := drv.Destroy(spec); err != nil {
			e.logf("  avertissement : %v", err) // on continue : la VM n'a peut-être jamais été créée
		}
		var rmErr error
		for i := 0; i < 10 && !spec.Adopted && spec.Dir != ""; i++ { // VM adoptée : l'hyperviseur a effacé ses fichiers, on ne touche à aucun dossier
			if rmErr = os.RemoveAll(spec.Dir); rmErr == nil {
				break
			}
			hv.Sleep(time.Second)
		}
		_ = os.Remove(spec.ConfigISO)
		if rmErr != nil {
			return fmt.Errorf("certains fichiers de %s sont encore utilisés (%v) : fermez sa fenêtre puis recommencez", vmName, rmErr)
		}
		return e.forgetVM(hypervisor, vmName)
	}
	return fmt.Errorf("action inconnue %q", action)
}

// setSpecID enregistre l'identifiant de la VM dans l'hyperviseur (UUID VirtualBox).
func (e *Env) setSpecID(hypervisor, specName, id string) {
	_ = e.updateState(EnvName(hypervisor), hypervisor, func(st *State) error {
		for i := range st.Specs {
			if st.Specs[i].Name == specName {
				st.Specs[i].ID = id
			}
		}
		return nil
	})
}

// featureDefault : valeur par défaut d'un paramètre de fonctionnalité dans le catalogue.
func (e *Env) featureDefault(feature, key string) string {
	for _, f := range e.CurrentCatalog().Features {
		if f.ID == feature {
			for _, p := range f.Params {
				if p.Key == key {
					return p.Default
				}
			}
		}
	}
	return ""
}

// startVM démarre une VM. VM Windows : le fichier d'avancement repart de zéro et son suivi est lancé ;
// à sa création (first) et avec l'interface web (Quiet), VirtualBox la démarre sans fenêtre et l'ouvre à la fin.
func (e *Env) startVM(drv hv.Driver, s hv.VMSpec, first bool) error {
	quiet := first && e.Quiet && s.StatusFile != "" && drv.Name() == "virtualbox"
	if s.StatusFile != "" {
		_ = os.MkdirAll(filepath.Dir(s.StatusFile), 0o755)
		_ = os.Remove(s.StatusFile)
	}
	if err := drv.Start(s, quiet); err != nil {
		return err
	}
	if s.StatusFile != "" && e.Mon != nil {
		e.Mon.set(s.Name, VMStatus{Text: "démarrage de la VM"}) // visible tout de suite dans la liste
		go e.watch(drv, s, quiet)
	}
	if quiet {
		e.logf("  (la fenêtre de %s s'ouvrira quand sa configuration sera terminée)", s.Name)
	}
	return nil
}

// Reconfigure change les ressources d'une VM : processeurs, mémoire, taille du disque (0 = inchangé).
// Une VM allumée est arrêtée proprement, modifiée, puis redémarrée. Le disque ne peut qu'être agrandi.
func (e *Env) Reconfigure(hypervisor, vmName string, cpus, memMB, diskGB int) error {
	drv, err := e.Driver(hypervisor)
	if err != nil {
		return err
	}
	st := e.loadEnv(hypervisor)
	idx := -1
	for i, r := range st.Request.VMs {
		if strings.EqualFold(r.Name, vmName) && i < len(st.Specs) {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("VM %q introuvable", vmName)
	}
	spec, req := st.Specs[idx], st.Request.VMs[idx]
	if cpus < 0 || cpus > 16 || (memMB != 0 && memMB < 256) {
		return fmt.Errorf("valeurs invalides (processeurs : 1 à 16, mémoire : 256 Mo au moins)")
	}
	cur := e.DiskGBOf(req.Template, spec)
	if diskGB != 0 {
		if strings.EqualFold(vmName, st.Router) {
			return fmt.Errorf("le disque de pfSense n'est pas modifiable")
		}
		if spec.Adopted {
			return fmt.Errorf("le disque d'une VM adoptée n'est pas modifiable depuis VM Factory")
		}
		if diskGB < cur {
			return fmt.Errorf("le disque fait %d Go : il peut être agrandi, pas réduit", cur)
		}
		if diskGB == cur {
			diskGB = 0
		}
	}
	if cpus == spec.CPUs {
		cpus = 0
	}
	if memMB == spec.MemoryMB {
		memMB = 0
	}
	if cpus == 0 && memMB == 0 && diskGB == 0 {
		return nil // rien à changer
	}
	wasRunning := drv.State(spec) == hv.StateRunning
	if wasRunning {
		e.logf("Arrêt de %s…", vmName)
		e.Mon.forget(spec.Name)
		if err := drv.Stop(spec); err != nil {
			return err
		}
	}
	e.logf("Modification de %s…", vmName)
	if err := drv.Reconfigure(spec, cpus, memMB, diskGB); err != nil {
		return err
	}
	if err := e.updateState(EnvName(hypervisor), hypervisor, func(st *State) error {
		for i := range st.Request.VMs {
			if strings.EqualFold(st.Request.VMs[i].Name, vmName) && i < len(st.Specs) {
				if cpus > 0 {
					st.Specs[i].CPUs = cpus
				}
				if memMB > 0 {
					st.Specs[i].MemoryMB = memMB
				}
				if diskGB > 0 {
					st.Specs[i].DiskGB = diskGB
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if wasRunning {
		e.logf("Redémarrage de %s…", vmName)
		return e.startVM(drv, spec, false)
	}
	return nil
}

// DiskGBOf : taille actuelle du disque d'une VM (celle demandée, sinon celle de son template).
func (e *Env) DiskGBOf(template string, spec hv.VMSpec) int {
	if spec.DiskGB > 0 {
		return spec.DiskGB
	}
	for _, t := range e.CurrentCatalog().Templates {
		if t.ID == template {
			return plan.TemplateDiskGB(t)
		}
	}
	return 0
}

// forgetVM retire une VM de l'environnement (son nom et son adresse redeviennent disponibles).
func (e *Env) forgetVM(hypervisor, vmName string) error {
	return e.updateState(EnvName(hypervisor), hypervisor, func(st *State) error {
		for i := range st.Request.VMs {
			if strings.EqualFold(st.Request.VMs[i].Name, vmName) && i < len(st.Specs) {
				st.Request.VMs = append(st.Request.VMs[:i], st.Request.VMs[i+1:]...)
				st.Specs = append(st.Specs[:i], st.Specs[i+1:]...)
				break
			}
		}
		if strings.EqualFold(st.Router, vmName) {
			st.Router = ""
		}
		return nil
	})
}

// VM supprimée directement dans l'hyperviseur : après 3 constats d'absence de suite (environ 15 s, pour ne pas
// réagir à un incident passager), VM Factory l'oublie et nettoie ses restes (dossier, CD de configuration).
var (
	missingMu   sync.Mutex
	missingSeen = map[string]int{}
)

const missingLimit = 3

func (e *Env) noteMissing(drv hv.Driver, hypervisor, vmName string, spec hv.VMSpec, missing bool) bool {
	key := hypervisor + "/" + strings.ToLower(vmName)
	if missing { // pendant une création, une VM peut ne pas encore exister (VMware : .vmx écrit à la fin)
		if !addMu.TryLock() {
			return false
		}
		addMu.Unlock()
	}
	missingMu.Lock()
	if !missing {
		delete(missingSeen, key)
		missingMu.Unlock()
		return false
	}
	missingSeen[key]++
	n := missingSeen[key]
	if n >= missingLimit {
		delete(missingSeen, key)
	}
	missingMu.Unlock()
	if n < missingLimit {
		return false
	}
	e.logf("%s a été supprimée en dehors de VM Factory : retirée de la liste", vmName)
	// Par prudence, ses fichiers ne sont effacés que si l'hyperviseur ne connaît plus son disque
	// (VM renommée ou déplacée par l'utilisateur, VirtualBox qui ne répond pas : on ne touche à rien).
	if d, ok := drv.(interface{ DiskInUse(hv.VMSpec) bool }); !spec.Adopted && spec.Dir != "" && (!ok || !d.DiskInUse(spec)) {
		_ = os.RemoveAll(spec.Dir)
		_ = os.Remove(spec.ConfigISO)
	}
	return e.forgetVM(hypervisor, vmName) == nil
}

// ---------- Vue de l'environnement pour l'interface ----------

type SubnetInfo struct {
	Name     string `json:"name"`
	CIDR     string `json:"cidr"`
	Gateway  string `json:"gateway"`
	Iface    string `json:"iface"` // em1, em2… dans pfSense
	Isolated bool   `json:"isolated,omitempty"`
	Relay    string `json:"relay,omitempty"`     // relais DHCP de pfSense vers ce serveur
	DHCPFrom string `json:"dhcp_from,omitempty"` // serveur DHCP de pfSense : plage distribuée
	DHCPTo   string `json:"dhcp_to,omitempty"`
	// RelayWarn : le relais pointe vers un serveur DHCP du labo qui ne sert pas ce réseau (ou vers une adresse inconnue)
	RelayWarn string `json:"relay_warn,omitempty"`
}

type VMInfo struct {
	Name     string            `json:"name"`
	Template string            `json:"template"`
	Net      string            `json:"net"` // nom du réseau pfSense, "nat", "bridge" ou "router"
	IP       string            `json:"ip"`
	DHCP     bool              `json:"dhcp"`
	CPUs     int               `json:"cpus"`
	MemoryMB int               `json:"memory_mb"`
	State    string            `json:"state"`             // running | off | missing | unknown
	WAN      string            `json:"wan,omitempty"`     // pfSense : adresse de sa carte WAN, si connue
	DiskGB   int               `json:"disk_gb"`           // taille actuelle du disque (0 = inconnue)
	OS       string            `json:"os"`                // linux | windows | freebsd
	User     string            `json:"user,omitempty"`    // compte de connexion (VM Linux)
	Config   *VMStatus         `json:"config,omitempty"`  // VM Windows : configuration en cours (absent une fois terminée)
	Domain   string            `json:"domain,omitempty"`  // contrôleur de domaine (ad-ds) : nom du domaine créé
	HVName   string            `json:"hv_name,omitempty"` // nom actuel dans l'hyperviseur, s'il a été renommé
	Adopted  bool              `json:"adopted,omitempty"` // créée hors de VM Factory, puis adoptée
	Version  string            `json:"version,omitempty"` // version de l'image utilisée à la création
	Update   string            `json:"update,omitempty"`  // nouvelle version de l'image publiée sur le serveur
	Features []string          `json:"features"`
	Scripts  map[string]string `json:"scripts,omitempty"` // logiciels ajoutés après la création : id -> version
}

type EnvInfo struct {
	Hypervisor  string       `json:"hypervisor"`
	Router      string       `json:"router"`
	RouterState string       `json:"router_state"`
	RouterPatch bool         `json:"router_patch,omitempty"` // pfSense accepte des modifications après sa création (agent v2)
	Subnets     []SubnetInfo `json:"subnets"`
	VMs         []VMInfo     `json:"vms"`
	Others      []hv.OtherVM `json:"others"` // autres VM de l'hyperviseur : lecture seule, jamais pilotées
}

// Info décrit l'environnement d'un hyperviseur, avec l'état réel de chaque VM (lu dans l'hyperviseur).
func (e *Env) Info(hypervisor string) EnvInfo {
	st := e.loadEnv(hypervisor)
	info := EnvInfo{Hypervisor: hypervisor, Router: st.Router, Subnets: []SubnetInfo{}, VMs: []VMInfo{}}
	var drv hv.Driver
	if d, err := e.Driver(hypervisor); err == nil {
		if _, err := d.Available(); err == nil {
			drv = d
		}
	}
	strict := false
	creating := !addMu.TryLock() // une création est-elle en cours ?
	if !creating {
		addMu.Unlock()
	}
	for i, r := range st.Request.VMs {
		if i >= len(st.Specs) {
			break
		}
		spec := st.Specs[i]
		vi := VMInfo{Name: r.Name, Template: r.Template, IP: r.IP, DHCP: r.DHCP || (r.Subnet != "" && r.IP == ""),
			CPUs: spec.CPUs, MemoryMB: spec.MemoryMB, State: "unknown", Features: r.Features,
			DiskGB: e.DiskGBOf(r.Template, spec), OS: spec.OS, User: r.User, Adopted: spec.Adopted, Scripts: r.Scripts}
		if spec.TemplateDisk != "" && r.Template != "" {
			vi.Version = filepath.Base(filepath.Dir(spec.TemplateDisk)) // cache/<modèle>/<version>/disk.vmdk
			for _, t := range e.CurrentCatalog().Templates {
				if t.ID == r.Template && t.Version != vi.Version && !strings.EqualFold(r.Name, st.Router) {
					vi.Update = t.Version
				}
			}
		}
		for _, f := range r.Features {
			if f == "ad-ds" { // le formulaire préremplit ce domaine pour « Joindre un domaine »
				vi.Domain = r.Params["ad-ds.domain"]
				if vi.Domain == "" {
					vi.Domain = e.featureDefault("ad-ds", "domain")
				}
			}
		}
		if c, ok := e.Mon.All()[spec.Name]; ok && !c.Done {
			vi.Config = &c
		}
		if vi.Features == nil {
			vi.Features = []string{}
		}
		switch {
		case strings.EqualFold(r.Name, st.Router):
			vi.Net = "router"
			for _, f := range r.Features {
				if f == "strict-dmz" {
					strict = true
				}
			}
		case r.Subnet != "":
			vi.Net = r.Subnet
		case r.Bridged:
			vi.Net = "bridge"
		default:
			vi.Net = "nat"
		}
		if drv != nil {
			vi.State = drv.State(spec)
			if vi.State != hv.StateMissing && vi.State != hv.StateUnknown {
				// VM créée avant le suivi par UUID : on l'enregistre maintenant, tant qu'elle porte encore son nom d'origine
				if d, ok := drv.(interface{ IDOf(hv.VMSpec) string }); ok && spec.ID == "" {
					if id := d.IDOf(spec); id != "" {
						e.setSpecID(hypervisor, spec.Name, id)
					}
				}
				if d, ok := drv.(interface{ CurrentName(hv.VMSpec) string }); ok && spec.ID != "" {
					if n := d.CurrentName(spec); n != "" && n != spec.Name {
						vi.HVName = n // renommée dans l'hyperviseur : on affiche son nom actuel
					}
				}
			}
			if (vi.State == hv.StateMissing && creating) || (isCreating(spec.Name) && vi.State != hv.StateRunning) {
				// pas encore visible dans l'hyperviseur (VMware : .vmx écrit à la fin), ou déjà inscrite mais disque
				// encore en cours de copie (Windows 11 : 24 Go, plusieurs minutes) : ne pas afficher « Éteinte »
				vi.State = "creating"
			}
			if e.noteMissing(drv, hypervisor, r.Name, spec, vi.State == hv.StateMissing) {
				continue // oubliée : n'apparaît plus
			}
			if w, ok := drv.(interface{ WANAddr(hv.VMSpec) string }); ok && strings.EqualFold(r.Name, st.Router) {
				vi.WAN = w.WANAddr(spec)
			}
		}
		if vi.Net == "router" {
			info.RouterState = vi.State
			info.RouterPatch = spec.Agent >= 2
		}
		info.VMs = append(info.VMs, vi)
	}
	if st.Router != "" && info.RouterState == "" { // pfSense vient d'être oublié (supprimé hors de VM Factory)
		st = e.loadEnv(hypervisor)
		info.Router = st.Router
	}
	if st.Router != "" {
		for i, s := range st.Request.Subnets {
			info.Subnets = append(info.Subnets, SubnetInfo{Name: s.Name, CIDR: s.CIDR, Gateway: s.Gateway, Relay: s.Relay, DHCPFrom: s.DHCPFrom, DHCPTo: s.DHCPTo,
				Iface: fmt.Sprintf("em%d", i+1), Isolated: strict && strings.EqualFold(s.Name, "lan_dmz")})
		}
		relayWarnings(&info, st.Request.VMs)
		if gw := routerIP(st); gw != "" {
			for i := range info.VMs {
				if info.VMs[i].Net == "router" {
					info.VMs[i].IP = gw
				}
			}
		}
	}
	info.Others = []hv.OtherVM{}
	if d, ok := drv.(interface {
		Others(map[string]bool) []hv.OtherVM
	}); ok && drv != nil {
		known := map[string]bool{}
		for _, sp := range e.loadEnv(hypervisor).Specs {
			known[sp.Name], known[sp.ID] = true, true
			if x, ok := drv.(interface{ VMXPath(hv.VMSpec) string }); ok {
				known[strings.ToLower(filepath.Clean(x.VMXPath(sp)))] = true
			}
		}
		for _, old := range e.List() { // VM des anciens labos (v1) : gérées dans leur propre section
			if st, err := e.LoadState(old); err == nil {
				for _, sp := range st.Specs {
					known[sp.Name], known[sp.ID] = true, true
				}
			}
		}
		delete(known, "")
		info.Others = d.Others(known)
	}
	return info
}

func routerIP(st *State) string {
	if len(st.Request.Subnets) > 0 {
		return st.Request.Subnets[0].Gateway
	}
	return ""
}

// OldLabs : laboratoires créés par la version 1 (à supprimer depuis l'interface).
func (e *Env) OldLabs() []string {
	var out []string
	for _, n := range e.List() {
		if !strings.HasPrefix(n, plan.EnvPrefix) {
			out = append(out, n)
		}
	}
	return out
}

// ---------- VM créées hors de VM Factory : pilotage simple et adoption ----------
// Jamais de suppression ni de modification d'une VM qui n'a pas été adoptée par l'utilisateur.

type otherDriver interface {
	Others(map[string]bool) []hv.OtherVM
	OtherSpec(id string) (hv.VMSpec, error)
}

// otherSpec vérifie que id désigne bien une VM hors VM Factory actuellement listée, et la décrit.
func (e *Env) otherSpec(hypervisor, id string) (hv.Driver, hv.VMSpec, error) {
	drv, err := e.Driver(hypervisor)
	if err != nil {
		return nil, hv.VMSpec{}, err
	}
	od, ok := drv.(otherDriver)
	if !ok {
		return nil, hv.VMSpec{}, fmt.Errorf("non disponible pour cet hyperviseur")
	}
	for _, o := range e.Info(hypervisor).Others {
		if o.ID == id {
			s, err := od.OtherSpec(id)
			return drv, s, err
		}
	}
	return nil, hv.VMSpec{}, fmt.Errorf("cette VM n'est pas (ou plus) dans la liste des autres VM")
}

// OtherAction : start | stop | show sur une VM hors VM Factory (rien d'autre : ni modification, ni suppression).
func (e *Env) OtherAction(hypervisor, id, action string) error {
	drv, s, err := e.otherSpec(hypervisor, id)
	if err != nil {
		return err
	}
	switch action {
	case "start":
		if err := checkMemory(int64(s.MemoryMB), "cette VM demande"); err != nil {
			return err
		}
		return drv.Start(s, false)
	case "stop":
		return drv.Stop(s)
	case "show":
		return drv.Show(s)
	}
	return fmt.Errorf("action non autorisée sur une VM hors VM Factory : %q", action)
}

// AdoptRequest : l'utilisateur indique le réseau de la VM (nat, bridge ou réseau pfSense) et, s'il la connaît, son adresse.
type AdoptRequest struct {
	Hypervisor string `json:"hypervisor"`
	ID         string `json:"id"`
	Net        string `json:"net"`
	IP         string `json:"ip"`
}

// Adopt fait d'une VM hors VM Factory une VM gérée (groupes, ressources, suppression). Sa configuration réseau
// n'est pas modifiée : le réseau indiqué sert au classement et à réserver son adresse.
func (e *Env) Adopt(ar AdoptRequest) error {
	addMu.Lock()
	defer addMu.Unlock()
	drv, s, err := e.otherSpec(ar.Hypervisor, ar.ID)
	if err != nil {
		return err
	}
	st := e.loadEnv(ar.Hypervisor)
	for _, r := range st.Request.VMs {
		if strings.EqualFold(r.Name, s.Name) {
			return fmt.Errorf("le nom %q est déjà pris par une VM de VM Factory : renommez l'une des deux dans l'hyperviseur", s.Name)
		}
	}
	req := model.VMRequest{Name: s.Name}
	switch ar.Net {
	case "nat", "":
	case "bridge":
		req.Bridged = true
	default:
		var sub *model.Subnet
		for i := range st.Request.Subnets {
			if st.Request.Subnets[i].Name == ar.Net {
				sub = &st.Request.Subnets[i]
			}
		}
		if sub == nil || st.Router == "" {
			return fmt.Errorf("réseau %q inconnu (il faut pfSense)", ar.Net)
		}
		req.Subnet = ar.Net
		ip := strings.TrimSpace(ar.IP)
		if ip == "" {
			if g, ok := drv.(interface{ GuestIP(hv.VMSpec) string }); ok {
				ip = g.GuestIP(s) // annoncée par les outils invités, s'ils sont installés
			}
		}
		if ip != "" {
			a, err := netip.ParseAddr(ip)
			p, _ := netip.ParsePrefix(sub.CIDR)
			if err != nil || !p.Contains(a) {
				return fmt.Errorf("l'adresse %s n'est pas dans %s (%s)", ip, sub.Name, sub.CIDR)
			}
			for _, r := range st.Request.VMs {
				if r.IP == ip {
					return fmt.Errorf("l'adresse %s est déjà celle de %s", ip, r.Name)
				}
			}
			req.IP = ip
		} else {
			req.DHCP = true // adresse inconnue : affichée « DHCP »
		}
	}
	e.logf("Adoption de %s (%s)", s.Name, ar.Net)
	return e.updateState(EnvName(ar.Hypervisor), ar.Hypervisor, func(st *State) error {
		st.Specs = append(st.Specs, s)
		st.Request.VMs = append(st.Request.VMs, req)
		return nil
	})
}

// relayWarnings signale les relais DHCP de pfSense qui ne mèneront à aucune adresse : serveur cible absent du labo,
// sans fonctionnalité « Serveur DHCP », ou qui sert un autre réseau (plage d'un autre réseau, ou son propre réseau
// faute de plage). Une étendue ajoutée à la main dans le serveur n'est pas visible d'ici : l'avertissement resterait.
func relayWarnings(info *EnvInfo, reqs []model.VMRequest) {
	byName := map[string]model.VMRequest{}
	for _, r := range reqs {
		byName[strings.ToLower(r.Name)] = r
	}
	for i := range info.Subnets {
		sn := &info.Subnets[i]
		if sn.Relay == "" {
			continue
		}
		pfx, err := netip.ParsePrefix(sn.CIDR)
		if err != nil {
			continue
		}
		var srv *VMInfo
		for j := range info.VMs {
			if info.VMs[j].IP == sn.Relay {
				srv = &info.VMs[j]
			}
		}
		if srv == nil {
			sn.RelayWarn = fmt.Sprintf("le relais envoie les demandes DHCP à %s, mais aucune VM du labo n'a cette adresse", sn.Relay)
			continue
		}
		req := byName[strings.ToLower(srv.Name)]
		hasDHCP := false
		for _, f := range req.Features {
			hasDHCP = hasDHCP || f == "dhcp-server"
		}
		if !hasDHCP {
			sn.RelayWarn = fmt.Sprintf("le relais envoie les demandes DHCP à %s (%s), qui n'a pas la fonctionnalité « Serveur DHCP »", srv.Name, sn.Relay)
			continue
		}
		probe := first(req.Params["dhcp-server.range_start"], req.Params["dhcp-server.range_end"])
		served := ""
		if probe != "" {
			if a, err := netip.ParseAddr(probe); err == nil && pfx.Contains(a) {
				continue // plage dans ce réseau : servi
			}
			served = "la plage " + probe
		} else {
			served = "son propre réseau (" + srv.Net + ")"
		}
		sn.RelayWarn = fmt.Sprintf("le relais envoie les demandes DHCP à %s (%s), mais son serveur DHCP ne sert que %s. "+
			"Indiquez une plage de %s (ex. %s à %s) à la création du serveur, ou ajoutez cette étendue dans le serveur",
			srv.Name, sn.Relay, served, sn.Name, hostAt(pfx, 50), hostAt(pfx, 150))
	}
}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// hostAt : n-ième adresse d'un réseau IPv4 (exemple de plage).
func hostAt(p netip.Prefix, n int) string {
	a := p.Masked().Addr().As4()
	v := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	v += uint32(n)
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String()
}

// keepAvailableFeatures : à la mise à jour d'une VM, on retire les fonctionnalités qui n'existent plus pour son système
// (ex. « Serveur web » retiré des VM Debian le 19/11 : remplacé par les scripts Nginx et Apache de la partie 4).
// La VM recréée est alors identique, sans cette fonctionnalité, au lieu d'un refus.
func (e *Env) keepAvailableFeatures(r model.VMRequest) []string {
	cat := e.CurrentCatalog()
	osName := ""
	for _, t := range cat.Templates {
		if t.ID == r.Template {
			osName = t.OS
		}
	}
	var keep []string
	for _, fid := range r.Features {
		ok := false
		for _, f := range cat.Features {
			if f.ID == fid {
				_, ok = f.Scripts[osName]
			}
		}
		if ok || osName == "" {
			keep = append(keep, fid)
		} else {
			e.logf("Fonctionnalité « %s » retirée : elle n'existe plus pour ce système (voir la partie 4, Ajouter des logiciels)", fid)
		}
	}
	return keep
}
