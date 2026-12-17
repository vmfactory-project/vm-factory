// Package deploy enchaîne toutes les étapes d'un laboratoire :
// plan -> téléchargement des templates -> CD de config -> création des VM -> démarrage.
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/isogen"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/plan"
)

// Downloader : ce dont deploy a besoin du client HTTP (permet de tester sans réseau).
type Downloader interface {
	Bytes(rel string) ([]byte, error)
	Download(ctx context.Context, rel, dest, sha string, p fetch.Progress) error
}

type Env struct {
	// Ctx : annulé par le bouton « Annuler le téléchargement » ; seul le téléchargement des images en tient compte
	// (une fois les VM en cours de création, on va jusqu'au bout). nil = jamais annulé.
	Ctx     context.Context
	DataDir string
	Net     Downloader
	Catalog model.Catalog
	// Driver renvoie le pilote pour le nom d'hyperviseur choisi.
	Driver func(name string) (hv.Driver, error)
	Log    func(format string, a ...any)
	// Progress(nom, fait, total) pour les barres de progression de l'interface.
	Progress func(what string, done, total int64)

	// Suivi de la configuration des VM Windows (monitor.go, apport de Julien).
	Mon *Monitor
	// Quiet : à la création, démarrer les VM Windows SANS fenêtre (VirtualBox) et ne l'ouvrir qu'à la fin de leur
	// configuration. À n'activer que si le lanceur reste ouvert (interface web) : c'est lui qui ouvre la fenêtre.
	Quiet bool
	// Délais du suivi (0 = valeurs par défaut) : intervalle de lecture, attente d'un premier signal, durée maximale.
	Poll, NoSignal, MaxWait time.Duration

	catMu   sync.Mutex
	offline bool
}

// CurrentCatalog renvoie le catalogue en cours (lecture protégée : il peut être rechargé pendant un déploiement).
func (e *Env) CurrentCatalog() model.Catalog {
	e.catMu.Lock()
	defer e.catMu.Unlock()
	return e.Catalog
}

// ReloadCatalog relit catalog.json sur le serveur : un template publié pendant que le lanceur tourne
// apparaît au rechargement de la page. En cas d'échec (serveur injoignable), l'ancien catalogue est conservé.
func (e *Env) ReloadCatalog() error {
	if e.Net == nil {
		return nil
	}
	b, err := e.Net.Bytes("catalog.json")
	if err != nil {
		e.setOffline(true)
		return err
	}
	var c model.Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		e.setOffline(true)
		return err
	}
	c.Account = model.LocalAccount
	e.catMu.Lock()
	e.Catalog = c
	e.offline = false
	e.catMu.Unlock()
	e.SaveLocalCatalog(b)
	e.prefetchScripts(c) // seulement les scripts absents du PC : rapide après la première fois
	return nil
}

func (e *Env) setOffline(v bool) { e.catMu.Lock(); e.offline = v; e.catMu.Unlock() }

// Offline : le serveur ne répond pas, le lanceur travaille avec la dernière copie du catalogue.
func (e *Env) Offline() bool { e.catMu.Lock(); defer e.catMu.Unlock(); return e.offline }

// Copie locale du catalogue : sans serveur (dossier d'images arrêté ou réseau coupé), le lanceur garde la liste des modèles
// et peut créer des VM avec les images déjà présentes sur le PC (ou copiées depuis un autre PC).
func LocalCatalogPath(dataDir string) string { return filepath.Join(dataDir, "catalog.json") }

func (e *Env) SaveLocalCatalog(b []byte) {
	p := LocalCatalogPath(e.DataDir)
	if old, err := os.ReadFile(p); err == nil && string(old) == string(b) {
		if _, err := os.Stat(filepath.Join(e.offlineDir(), "catalog.json")); err == nil {
			return
		}
	}
	writeAtomic(p, b)
	writeAtomic(filepath.Join(e.offlineDir(), "catalog.json"), b) // voyage avec les images (dossier partagé)
}

func (e *Env) logf(f string, a ...any) {
	if e.Log != nil {
		e.Log(f, a...)
	}
}

// State est écrit dans <labdir>/state.json : permet démarrer/arrêter/détruire plus tard.
type State struct {
	Request model.LabRequest `json:"request"`
	Specs   []hv.VMSpec      `json:"specs"`
	Router  string           `json:"router,omitempty"` // environnement (v2) : nom de la VM pfSense, si elle existe
}

func (e *Env) labDir(name string) string { return filepath.Join(e.DataDir, "labs", name) }

func (e *Env) cachePath(t model.Template) string {
	return filepath.Join(e.DataDir, "cache", t.ID, t.Version, "disk.vmdk")
}

// Deploy crée et démarre le laboratoire.
func (e *Env) Deploy(req model.LabRequest, start bool) (*State, error) {
	if _, err := os.Stat(e.labDir(req.Name)); err == nil {
		return nil, fmt.Errorf("le laboratoire %q existe déjà (supprimez-le d'abord)", req.Name)
	}
	drv, err := e.Driver(req.Hypervisor)
	if err != nil {
		return nil, err
	}
	if _, err := drv.Available(); err != nil {
		return nil, err
	}
	e.logf("Préparation du plan réseau et des fichiers de configuration…")
	lab, err := plan.Resolve(e.CurrentCatalog(), req, e.fetchFile)
	if err != nil {
		return nil, err
	}

	// 1. Templates (un seul téléchargement par template, partagé entre les VM et les labos)
	if err := e.downloadTemplates(lab.VMs); err != nil {
		return nil, err
	}

	// 2. Création des VM
	st := &State{Request: req}
	dir := e.labDir(req.Name)
	ordered := append([]*plan.VM(nil), lab.VMs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Tmpl.Role == "router" && ordered[j].Tmpl.Role != "router" })
	for _, v := range ordered {
		spec, err := e.prepareVM(dir, lab, v)
		if err != nil {
			return nil, err
		}
		e.logf("Création de la VM %s…", v.Name)
		// l'état est écrit AVANT la création : en cas d'échec partiel, "supprimer" nettoie tout
		st.Specs = append(st.Specs, spec)
		if err := e.saveState(req.Name, st); err != nil {
			return nil, err
		}
		if err := drv.Create(spec); err != nil {
			return nil, fmt.Errorf("création de %s : %w (le laboratoire partiel peut être supprimé avec « destroy »)", v.Name, err)
		}
	}
	if start {
		if err := e.Start(req.Name); err != nil {
			return st, err
		}
	}
	return st, nil
}

// ErrStopped : création arrêtée par « Tout arrêter » (fermeture du lanceur) ; les VM de ce lot ont été supprimées.
var ErrStopped = errors.New("création arrêtée : les VM en cours de création ont été supprimées")

// cleaning : nombre de nettoyages « Tout arrêter » en cours. Tant qu'il est nul, le serveur interrompt les commandes
// de l'hyperviseur lancées par la création ; ensuite, il laisse le nettoyage travailler.
var cleaning atomic.Int32

// CleaningUp : un nettoyage après « Tout arrêter » est-il en cours ?
func CleaningUp() bool { return cleaning.Load() > 0 }

// aborted : arrêt demandé (« Annuler le téléchargement » ou « Tout arrêter »).
func (e *Env) aborted() bool { return e.Ctx != nil && e.Ctx.Err() != nil }

// ErrCanceled : création arrêtée pendant le téléchargement des images, avant toute création ou suppression de VM.
var ErrCanceled = errors.New("téléchargement annulé : aucune VM n'a été créée ni modifiée")

// downloadTemplates télécharge (une fois) le disque de chaque template utilisé.
func (e *Env) downloadTemplates(vms []*plan.VM) error {
	seen := map[string]bool{}
	for _, v := range vms {
		t := v.Tmpl
		if seen[t.ID] {
			continue
		}
		seen[t.ID] = true
		if _, err := os.Stat(e.cachePath(t)); err == nil && t.Disk.SHA256 == "" {
			continue // version gardée sur le PC (déjà vérifiée à son téléchargement)
		}
		e.logf("Template %s (%s)…", t.Name, t.Version)
		id := t.ID
		err := e.Net.Download(e.Ctx, t.Disk.File, e.cachePath(t), t.Disk.SHA256, func(d, tot int64) {
			if e.Progress != nil {
				e.Progress(id, d, tot)
			}
		})
		if errors.Is(err, fetch.ErrCanceled) {
			e.logf("Téléchargement de %s annulé : partie déjà reçue effacée.", t.Name)
			return ErrCanceled
		}
		if err != nil {
			return fmt.Errorf("téléchargement de %s : %w", t.ID, err)
		}
	}
	return nil
}

// prepareVM écrit le CD de configuration de la VM et renvoie sa description pour l'hyperviseur.
// vms/<nom> est créé par l'hyperviseur lui-même ; le CD de config vit à côté, dans cfg/.
func (e *Env) prepareVM(dir string, lab *plan.Lab, v *plan.VM) (hv.VMSpec, error) {
	if err := os.MkdirAll(filepath.Join(dir, "cfg"), 0o755); err != nil {
		return hv.VMSpec{}, err
	}
	var files []isogen.File
	for n, b := range v.ConfigFiles {
		files = append(files, isogen.File{Name: n, Data: b})
	}
	iso := filepath.Join(dir, "cfg", v.DisplayName+".iso")
	if err := os.WriteFile(iso, isogen.Build("LABCFG", files), 0o644); err != nil {
		return hv.VMSpec{}, err
	}
	spec := hv.VMSpec{
		Name: v.DisplayName, Dir: filepath.Join(dir, "vms", v.DisplayName), OS: v.Tmpl.OS,
		VBoxType: v.Tmpl.HW.VBoxOSType, VMwareOS: v.Tmpl.HW.VMwareGuest,
		CPUs: v.CPUs, MemoryMB: v.MemMB, DiskGB: v.DiskGB, NICModel: v.Tmpl.HW.NICModel, TemplateDisk: e.cachePath(v.Tmpl),
		ConfigISO: iso, NICs: v.NICs, LabID: lab.ID,
	}
	if v.Tmpl.Role == "router" && v.Tmpl.Agent >= 2 { // agent pfSense v2 : modifications ponctuelles, réponses sur COM1
		spec.Agent = v.Tmpl.Agent
		spec.SerialLog = filepath.Join(dir, "status", v.DisplayName+".log")
		if err := os.MkdirAll(filepath.Dir(spec.SerialLog), 0o755); err != nil {
			return hv.VMSpec{}, err
		}
	}
	if v.Tmpl.OS == "windows" { // l'agent Windows écrit son avancement sur COM1 -> fichier de l'hôte
		spec.StatusFile = filepath.Join(dir, "status", v.DisplayName+".log")
		if err := os.MkdirAll(filepath.Dir(spec.StatusFile), 0o755); err != nil {
			return hv.VMSpec{}, err
		}
	}
	return spec, nil
}

func (e *Env) saveState(name string, st *State) error {
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := os.MkdirAll(e.labDir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(e.labDir(name), "state.json"), b, 0o644)
}

func (e *Env) LoadState(name string) (*State, error) {
	b, err := os.ReadFile(filepath.Join(e.labDir(name), "state.json"))
	if err != nil {
		return nil, fmt.Errorf("laboratoire %q introuvable", name)
	}
	var st State
	return &st, json.Unmarshal(b, &st)
}

// List renvoie les noms des laboratoires existants.
func (e *Env) List() []string {
	ents, _ := os.ReadDir(filepath.Join(e.DataDir, "labs"))
	var out []string
	for _, d := range ents {
		if d.IsDir() {
			out = append(out, d.Name())
		}
	}
	return out
}

// Start démarre les VM (routeur d'abord pour qu'il soit prêt quand les autres demandent leur réseau).
func (e *Env) Start(name string) error {
	st, err := e.LoadState(name)
	if err != nil {
		return err
	}
	drv, err := e.Driver(st.Request.Hypervisor)
	if err != nil {
		return err
	}
	for _, s := range st.Specs {
		e.logf("Démarrage de %s…", s.Name)
		if err := drv.Start(s, false); err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) Stop(name string) error {
	st, err := e.LoadState(name)
	if err != nil {
		return err
	}
	drv, err := e.Driver(st.Request.Hypervisor)
	if err != nil {
		return err
	}
	var first error
	for i := len(st.Specs) - 1; i >= 0; i-- {
		if err := drv.Stop(st.Specs[i]); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Destroy supprime les VM puis le dossier du laboratoire (les templates restent en cache).
// Un laboratoire sans state.json (création interrompue) peut aussi être supprimé : on efface son dossier.
func (e *Env) Destroy(name string) error {
	dir := e.labDir(name)
	st, err := e.LoadState(name)
	if err != nil {
		if _, serr := os.Stat(dir); serr != nil {
			return err
		}
		st = nil
	}
	if st != nil {
		drv, err := e.Driver(st.Request.Hypervisor)
		if err != nil {
			return err
		}
		for _, s := range st.Specs {
			e.logf("Suppression de %s…", s.Name)
			if err := drv.Destroy(s); err != nil {
				e.logf("  avertissement : %v", err) // on continue : la VM n'a peut-être jamais été créée
			}
		}
	}
	// Sous Windows, un fichier (journal de la VM…) peut rester verrouillé quelques secondes après l'arrêt
	var rmErr error
	for i := 0; i < 10; i++ {
		if rmErr = os.RemoveAll(dir); rmErr == nil {
			return nil
		}
		hv.Sleep(time.Second)
	}
	if st != nil {
		_ = e.saveState(name, st) // le laboratoire reste visible : on pourra réessayer
	}
	return fmt.Errorf("certains fichiers du laboratoire sont encore utilisés (%v). Fermez les fenêtres des VM, puis cliquez de nouveau sur « Supprimer »", rmErr)
}
