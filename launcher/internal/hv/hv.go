// Package hv pilote VirtualBox et VMware Workstation en ligne de commande.
// Tout passe par une interface Runner : en mode --dry-run les commandes sont
// seulement affichées (utile pour comprendre, déboguer et tester sans hyperviseur).
package hv

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/plan"
)

// Runner exécute une commande externe.
type Runner interface {
	Run(name string, args ...string) (string, error)
}

type ExecRunner struct{ Log func(string) }

func (e ExecRunner) Run(name string, args ...string) (string, error) {
	if e.Log != nil {
		e.Log("$ " + quoteCmd(name, args))
	}
	// La sortie va dans un fichier temporaire et non dans un « tube » : sous Windows, « vmrun start » lance
	// VMware Workstation, qui hérite de la sortie. Avec un tube, on attendrait que l'utilisateur ferme VMware.
	cmd := exec.Command(name, args...)
	f, ferr := os.CreateTemp("", "vmfactory-cmd-*.log")
	if ferr == nil {
		cmd.Stdout, cmd.Stderr = f, f
	}
	err := cmd.Start()
	if err == nil {
		track(cmd, true)
		err = cmd.Wait()
		track(cmd, false)
	}
	var out []byte
	if ferr == nil {
		f.Close()
		out, _ = os.ReadFile(f.Name())
		_ = os.Remove(f.Name()) // peut échouer sous Windows si un processus lancé garde le fichier : sans gravité
	}
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, fmt.Errorf("%s : %w\n%s", name, err, s)
	}
	return s, nil
}

// RunProgress : comme Run, en suivant l'avancement affiché par la commande (« 0%...10%... » de VBoxManage,
// « 10% done » de vmware-vdiskmanager) : progress reçoit chaque nouveau pourcentage.
func (e ExecRunner) RunProgress(progress func(int), name string, args ...string) (string, error) {
	if e.Log != nil {
		e.Log("$ " + quoteCmd(name, args))
	}
	cmd := exec.Command(name, args...)
	f, err := os.CreateTemp("", "vmfactory-cmd-*.log")
	if err != nil {
		return e.Run(name, args...)
	}
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", fmt.Errorf("%s : %w", name, err)
	}
	track(cmd, true)
	defer track(cmd, false)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	last := -1
	var werr error
	for running := true; running; {
		select {
		case werr = <-done:
			running = false
		case <-time.After(time.Second):
		}
		if b, err := os.ReadFile(f.Name()); err == nil {
			if p := lastPercent(string(b)); p > last {
				last = p
				progress(p)
			}
		}
	}
	f.Close()
	out, _ := os.ReadFile(f.Name())
	_ = os.Remove(f.Name())
	s := strings.TrimSpace(string(out))
	if werr != nil {
		return s, fmt.Errorf("%s : %w\n%s", name, werr, s)
	}
	return s, nil
}

// Commandes en cours (VBoxManage, vmrun, vmware-vdiskmanager…), pour « Tout arrêter » : AbortRunning les interrompt,
// puis le lanceur supprime ce qui était en cours de création. Les commandes lancées ensuite s'exécutent normalement.
var (
	runMu   sync.Mutex
	running = map[*exec.Cmd]bool{}
)

func track(c *exec.Cmd, on bool) {
	runMu.Lock()
	defer runMu.Unlock()
	if on {
		running[c] = true
	} else {
		delete(running, c)
	}
}

// AbortRunning interrompt toutes les commandes de l'hyperviseur en cours.
func AbortRunning() {
	runMu.Lock()
	defer runMu.Unlock()
	for c := range running {
		if c.Process != nil {
			_ = c.Process.Kill()
		}
	}
}

var rePercent = regexp.MustCompile(`(\d{1,3})\s*%`)

// lastPercent : dernier pourcentage d'une sortie de commande (-1 s'il n'y en a pas).
func lastPercent(out string) int {
	m := rePercent.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		return -1
	}
	p, _ := strconv.Atoi(m[len(m)-1][1])
	if p > 100 {
		return -1
	}
	return p
}

// runProgress utilise RunProgress quand l'exécuteur le propose (sinon : Run, sans avancement).
func runProgress(r Runner, progress func(int), name string, args ...string) (string, error) {
	if progress != nil {
		if p, ok := r.(interface {
			RunProgress(func(int), string, ...string) (string, error)
		}); ok {
			return p.RunProgress(progress, name, args...)
		}
	}
	return r.Run(name, args...)
}

// RunQuiet : comme Run, sans écrire la commande dans le journal (interrogations répétées de l'état des VM).
func (e ExecRunner) RunQuiet(name string, args ...string) (string, error) {
	return ExecRunner{}.Run(name, args...)
}

// runQuiet utilise RunQuiet quand l'exécuteur le propose.
// spawn lance une commande sans attendre sa fin (fenêtre d'une VM déjà démarrée).
// Runner sans Spawn (tests) : la commande est simplement exécutée.
func spawn(r Runner, name string, args ...string) error {
	if s, ok := r.(interface{ Spawn(string, ...string) error }); ok {
		return s.Spawn(name, args...)
	}
	_, err := r.Run(name, args...)
	return err
}

func (e ExecRunner) Spawn(name string, args ...string) error {
	if e.Log != nil {
		e.Log("$ " + quoteCmd(name, args) + " &")
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s : %w", name, err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func runQuiet(r Runner, name string, args ...string) (string, error) {
	if q, ok := r.(interface {
		RunQuiet(string, ...string) (string, error)
	}); ok {
		return q.RunQuiet(name, args...)
	}
	return r.Run(name, args...)
}

// États d'une VM vus par l'hyperviseur.
const (
	StateRunning = "running"
	StateOff     = "off"
	StateMissing = "missing" // inconnue de l'hyperviseur (supprimée à la main, ou création échouée)
	StateUnknown = "unknown" // l'hyperviseur n'a pas répondu
)

// Sleep : pause entre deux tentatives (remplacée dans les tests).
var Sleep = time.Sleep

// DryRunner mémorise les commandes sans rien exécuter.
type DryRunner struct {
	Log   func(string)
	Calls []string
}

func (d *DryRunner) Run(name string, args ...string) (string, error) {
	c := quoteCmd(name, args)
	d.Calls = append(d.Calls, c)
	if d.Log != nil {
		d.Log("[dry-run] " + c)
	}
	return "", nil
}

func quoteCmd(name string, args []string) string {
	parts := []string{fmt.Sprintf("%q", name)}
	for i, a := range args {
		if i > 0 && (args[i-1] == "-gp" || args[i-1] == "--password") { // mot de passe d'une VM : jamais dans le journal
			parts = append(parts, "****")
			continue
		}
		if strings.ContainsAny(a, " \t\"'") || a == "" {
			parts = append(parts, fmt.Sprintf("%q", a))
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}

// VMSpec : tout ce qu'il faut pour créer une VM.
type VMSpec struct {
	Name         string // nom dans l'hyperviseur
	Dir          string // dossier de la VM
	OS           string // linux | windows | freebsd
	VBoxType     string
	VMwareOS     string
	CPUs         int
	MemoryMB     int
	DiskGB       int // taille voulue du disque (0 = celle du template)
	NICModel     string
	TemplateDisk string // vmdk du template (lecture seule, partagé)
	ConfigISO    string // CD de configuration
	NICs         []plan.NIC
	LabID        string
	// StatusFile : fichier de l'hôte relié au port série COM1 de la VM, où l'agent Windows écrit son avancement
	// (« LF|STEP|… », « LF|DONE|… »). Vide = pas de suivi. (Apport de Julien, partie Windows.)
	StatusFile string `json:",omitempty"`
	// SerialLog : même chose pour pfSense (réponses de son agent aux modifications ponctuelles), sans suivi d'installation.
	SerialLog string `json:",omitempty"`
	// Agent : version de l'agent de l'image (pfSense 2 = modifications ponctuelles possibles après la création).
	Agent int `json:",omitempty"`
	// Adopted : VM créée hors de VM Factory puis « adoptée » par l'utilisateur. Ses fichiers ne sont pas rangés par VM Factory :
	// seul l'hyperviseur les supprime (jamais de nettoyage de dossier), et son disque n'est pas agrandi.
	Adopted bool `json:",omitempty"`
	// ID : identifiant de la VM dans l'hyperviseur (UUID VirtualBox), connu après la création ; suit les renommages.
	ID string `json:",omitempty"`
	// Progress reçoit l'avancement (0-100) de la copie du disque pendant la création (non enregistré).
	Progress func(pct int) `json:"-"`
}

// Driver est implémenté par VirtualBox et VMware.
type Driver interface {
	Name() string
	Available() (string, error) // chemin de l'outil ou erreur explicite
	Create(s VMSpec) error      // convertit le disque, crée la VM, attache le CD de config
	Start(s VMSpec, headless bool) error
	Stop(s VMSpec) error // arrêt propre (bouton d'alimentation), puis forcé s'il n'aboutit pas
	Destroy(s VMSpec) error
	State(s VMSpec) string // StateRunning, StateOff ou StateMissing
	// Reconfigure change processeurs, mémoire et taille du disque (0 = inchangé) d'une VM ÉTEINTE.
	// Le disque ne peut qu'être agrandi ; l'agent de la VM étend la partition au démarrage suivant.
	Reconfigure(s VMSpec, cpus, memMB, diskGB int) error
	// Show ouvre la fenêtre d'une VM démarrée sans fenêtre (VirtualBox) ; sans effet sous VMware.
	Show(s VMSpec) error
}

// SerialPath : fichier relié au port série COM1 (suivi Windows ou réponses de l'agent pfSense), vide s'il n'y en a pas.
func (s VMSpec) SerialPath() string {
	if s.StatusFile != "" {
		return s.StatusFile
	}
	return s.SerialLog
}

// ConfigMedia : changer le CD de configuration d'une VM existante (modifications ponctuelles de pfSense).
// Live indique si le CD peut être changé VM allumée (VirtualBox) ; sinon la VM doit être éteinte (VMware).
type ConfigMedia interface {
	SetConfigISO(s VMSpec, iso string) error
	LiveMedia() bool
}

// OtherVM : VM de l'hyperviseur qui n'a pas été créée par VM Factory. Affichée pour information seulement :
// le lanceur ne la démarre, ne l'arrête, ne la modifie et ne la supprime jamais.
type OtherVM struct {
	ID    string `json:"id"` // UUID (VirtualBox) ou chemin du .vmx (VMware)
	Name  string `json:"name"`
	State string `json:"state"` // running | off
}

// guessOS : système d'après le type déclaré dans l'hyperviseur (ostype VirtualBox, guestOS VMware).
func guessOS(t string) string {
	t = strings.ToLower(t)
	switch {
	case strings.Contains(t, "win"):
		return "windows"
	case strings.Contains(t, "freebsd"):
		return "freebsd"
	case t != "" && !strings.Contains(t, "other"):
		return "linux"
	}
	return ""
}

// ToolsISO : ISO des outils invités fournie par l'hyperviseur installé (remplaçable dans les tests).
// Elle est attachée comme second CD aux VM Windows ; la fonctionnalité « guest-tools » les installe au premier démarrage.
// Les images restent neutres (sans outils propres à un hyperviseur), donc utilisables sous VirtualBox ET VMware.
var ToolsISO = func(paths ...string) string { return firstExisting(paths...) }

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func lookPathOr(name string, extra ...string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return firstExisting(extra...)
}
