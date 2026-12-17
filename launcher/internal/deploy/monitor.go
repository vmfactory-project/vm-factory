package deploy

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/hv"
)

// VMStatus : avancement de la configuration d'une VM Windows, écrit par l'agent lab-init dans le port série COM1
// (une ligne « LF|STEP|<étape>|<total>|<texte> », puis « LF|DONE|<total>|<total>|<texte> » à la fin).
type VMStatus struct {
	Text  string `json:"text"`
	Step  int    `json:"step"`
	Total int    `json:"total"`
	Done  bool   `json:"done"`
}

// Monitor mémorise l'avancement de toutes les VM suivies (lu par l'interface web).
type Monitor struct {
	mu  sync.Mutex
	st  map[string]VMStatus
	gen map[string]int
}

func NewMonitor() *Monitor { return &Monitor{st: map[string]VMStatus{}, gen: map[string]int{}} }

func (m *Monitor) set(vm string, s VMStatus) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.st[vm] = s
	m.mu.Unlock()
}

// begin démarre un nouveau suivi pour la VM et invalide les précédents (redémarrage d'un labo).
func (m *Monitor) begin(vm string) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gen[vm]++
	return m.gen[vm]
}

// forget arrête le suivi en cours de la VM (arrêt, redémarrage ou suppression) et efface son avancement.
func (m *Monitor) forget(vm string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gen[vm]++
	delete(m.st, vm)
}

func (m *Monitor) current(vm string, g int) bool {
	if m == nil {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gen[vm] == g
}

// All renvoie une copie de l'avancement de toutes les VM.
func (m *Monitor) All() map[string]VMStatus {
	out := map[string]VMStatus{}
	if m == nil {
		return out
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.st {
		out[k] = v
	}
	return out
}

// parseStatus lit la dernière ligne « LF|… » valide d'un fichier d'avancement.
func parseStatus(b []byte) (VMStatus, bool) {
	var last VMStatus
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		i := strings.Index(line, "LF|")
		if i < 0 {
			continue
		}
		p := strings.SplitN(strings.TrimSpace(line[i+3:]), "|", 4)
		if len(p) < 4 || (p[0] != "STEP" && p[0] != "DONE") {
			continue
		}
		step, err1 := strconv.Atoi(p[1])
		total, err2 := strconv.Atoi(p[2])
		if err1 != nil || err2 != nil {
			continue
		}
		last = VMStatus{Text: strings.Trim(p[3], "\x00\r "), Step: step, Total: total, Done: p[0] == "DONE"}
		found = true
	}
	return last, found
}

func (e *Env) durations() (poll, noSignal, maxWait time.Duration) {
	poll, noSignal, maxWait = e.Poll, e.NoSignal, e.MaxWait
	if poll == 0 {
		poll = 3 * time.Second
	}
	if noSignal == 0 {
		// pas un mot de la VM (agent ancien, pas de port série) : on ouvre la fenêtre quand même. 20 min : le premier
		// démarrage de Windows après sysprep (OOBE) dépasse 8 min dans un PC lent ou sous Proxmox (constaté avec Windows 11).
		noSignal = 20 * time.Minute
	}
	if maxWait == 0 {
		maxWait = 90 * time.Minute
	}
	return
}

// watch suit l'avancement d'une VM (adapté à la v2 : une VM éteinte entre-temps n'est jamais rallumée) et, quand elle a fini (ou qu'on n'en entend plus parler), ouvre sa fenêtre.
// show=false : la fenêtre est déjà ouverte (VMware), on se contente d'afficher l'avancement.
func (e *Env) watch(drv hv.Driver, s hv.VMSpec, show bool) {
	poll, noSignal, maxWait := e.durations()
	g := e.Mon.begin(s.Name)
	start := time.Now()
	e.Mon.set(s.Name, VMStatus{Text: "démarrage de la VM"})
	open := func() {
		if !show {
			return
		}
		// VM éteinte entre-temps : surtout ne pas la rallumer (VirtualBoxVM --startvm la démarrerait)
		if st := drv.State(s); st != hv.StateRunning && st != hv.StateUnknown {
			return
		}
		if err := drv.Show(s); err != nil {
			e.logf("Fenêtre de %s : %v (ouvrez-la depuis votre hyperviseur)", s.Name, err)
		}
	}
	seen, opened := false, false
	openOnce := func() {
		if !opened {
			opened = true
			open()
		}
	}
	for {
		time.Sleep(poll)
		if !e.Mon.current(s.Name, g) {
			return
		}
		if b, err := os.ReadFile(s.StatusFile); err == nil {
			if st, ok := parseStatus(b); ok {
				seen = true
				e.Mon.set(s.Name, st)
				if st.Done {
					openOnce()
					return
				}
			}
		}
		el := time.Since(start)
		if !seen && !opened && el > noSignal {
			// Pas encore de nouvelles (premier démarrage très lent, agent ancien…) : on ouvre la fenêtre par sécurité,
			// mais on CONTINUE de suivre la VM : ses étapes suivantes s'afficheront dès qu'elle les enverra.
			e.Mon.set(s.Name, VMStatus{Text: "en attente de nouvelles de la VM (fenêtre ouverte)"})
			openOnce()
		}
		if el > maxWait {
			e.Mon.set(s.Name, VMStatus{Text: "délai dépassé : fenêtre ouverte", Done: true})
			openOnce()
			return
		}
	}
}
