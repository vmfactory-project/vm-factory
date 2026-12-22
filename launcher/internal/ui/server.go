// Package ui sert l'interface web locale du lanceur (127.0.0.1 uniquement).
// Sécurité : écoute en local, jeton aléatoire obligatoire sur l'API, vérification de l'en-tête Host
// (contre le "DNS rebinding") — une page web quelconque ne peut donc pas piloter vos VM.
package ui

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"vmfactory/launcher/internal/fetch"

	"vmfactory/launcher/internal/deploy"
	"vmfactory/launcher/internal/hostinfo"
	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/serveur"
)

//go:embed web
var webFS embed.FS

type Job struct {
	ID       string              `json:"id"`
	Logs     []string            `json:"logs"`
	Progress map[string][2]int64 `json:"progress"`
	Done     bool                `json:"done"`
	Error    string              `json:"error,omitempty"`
	Kind     string              `json:"kind,omitempty"` // « script » : ajout de logiciel (ne bloque pas les créations)
	// Création de VM : noms des VM et VM remplacée, pour que la page rouverte (F5, changement de langue) la retrouve
	Names    []string `json:"names,omitempty"`
	Recreate string   `json:"recreate,omitempty"`
	Canceled bool     `json:"canceled,omitempty"` // arrêtée par « Annuler le téléchargement »
	cancel   context.CancelFunc
}

type Server struct {
	Env         *deploy.Env
	Hypervisors func() map[string]string // nom -> "" si dispo, sinon message d'erreur
	Token       string
	Addr        string
	ServerURL   string // source des images (affichée dans l'en-tête) ; protégée par mu
	// Source : source des images en cours, remplaçable depuis l'interface (« Source des images »).
	Source *fetch.Switch
	// SourceForced : source imposée par l'option -server au lancement (pour cette exécution).
	SourceForced bool
	pxLocal      *serveur.Server // VM Factory pour Proxmox intégré (« Depuis ce PC »), protégé par mu
	pxHandler    http.Handler
	relay        *relay // relais de l'onglet « Proxmox » vers le conteneur (relais.go), protégé par mu
	Version      string // version de ce lanceur (AAAAMMJJ.HHMM, « dev » si compilé à la main)
	// OpenFolder ouvre un dossier dans l'explorateur de fichiers (fourni par main ; nil = indisponible).
	OpenFolder func(dir string) error
	// Quit arrête le lanceur (bouton « Quitter » ; fourni par main ; nil = indisponible).
	Quit func()

	mu   sync.Mutex
	jobs map[string]*Job
	// Présence de la page : dernière requête reçue, et fermeture signalée par la page (onglet ou navigateur fermé)
	seen     bool
	lastSeen time.Time
	bye      time.Time
}

func New(env *deploy.Env, hyp func() map[string]string) *Server {
	b := make([]byte, 16)
	rand.Read(b)
	return &Server{Env: env, Hypervisors: hyp, Token: hex.EncodeToString(b), jobs: map[string]*Job{}}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/state", s.api(s.state))
	mux.HandleFunc("/api/deploy", s.api(s.deploy))
	mux.HandleFunc("/api/job", s.api(s.job))
	mux.HandleFunc("/api/job/cancel", s.api(s.cancelJob))
	mux.HandleFunc("/api/lab/", s.api(s.labAction))
	mux.HandleFunc("/api/vms", s.api(s.addVMs))
	mux.HandleFunc("/api/vm/", s.api(s.vmAction))
	mux.HandleFunc("/api/cache/clear", s.api(s.clearCache))
	mux.HandleFunc("/api/status", s.api(s.vmStatus))
	mux.HandleFunc("/api/cache/open", s.api(s.openCache))
	mux.HandleFunc("/api/other", s.api(s.otherVM))
	mux.HandleFunc("/api/cache/delete", s.api(s.deleteImage))
	mux.HandleFunc("/api/prefs", s.api(s.prefs))
	mux.HandleFunc("/api/source", s.api(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			s.sourceSet(w, r)
		} else {
			s.sourceGet(w, r)
		}
	}))
	mux.HandleFunc("/api/source/tester", s.api(s.sourceTest))
	mux.HandleFunc("/api/source/proxmox", s.api(s.sourceProxmox))
	mux.HandleFunc("/api/source/proxmox/via", s.api(s.sourceProxmoxVia))
	mux.HandleFunc("/api/source/proxmox/tester", s.api(s.sourceProxmoxTest))
	// Onglet « Proxmox » : la page du conteneur dessinée dans le lanceur, et ses données relayées (relais.go)
	mux.HandleFunc("/px/page.css", s.pxPage)
	mux.HandleFunc("/px/page.html", s.pxPage)
	mux.HandleFunc("/px/page.js", s.pxPage)
	mux.HandleFunc("/px/en.json", s.pxPage)
	mux.HandleFunc("/px/head.css", s.pxPage)
	mux.HandleFunc("/px/api/", s.pxAPI)
	mux.HandleFunc("/api/router/relay", s.api(s.routerRelay))
	mux.HandleFunc("/api/router/dhcp", s.api(s.routerDHCP))
	mux.HandleFunc("/api/quit", s.api(s.quit))
	mux.HandleFunc("/api/scripts/run", s.api(s.runScript))
	mux.HandleFunc("/api/ping", s.api(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]string{"ok": "1"}) }))
	mux.HandleFunc("/api/version", s.api(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]string{"version": s.Version}) }))
	// Page fermée (navigator.sendBeacon : pas d'en-tête possible, le jeton est dans l'adresse)
	mux.HandleFunc("/api/bye", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == s.Token {
			s.mu.Lock()
			s.bye = time.Now()
			s.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return s.guard(mux)
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "hôte refusé", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) api(h func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Token") != s.Token {
			http.Error(w, "jeton invalide", http.StatusUnauthorized)
			return
		}
		s.mu.Lock()
		s.seen, s.lastSeen = true, time.Now()
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
func fail(w http.ResponseWriter, code int, err error) {
	w.WriteHeader(code)
	writeJSON(w, map[string]string{"error": err.Error()})
}

type labInfo struct {
	Name       string   `json:"name"`
	Hypervisor string   `json:"hypervisor"`
	VMs        []string `json:"vms"`
	Broken     bool     `json:"broken,omitempty"` // création interrompue : seul « Supprimer » est proposé
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	if err := s.Env.ReloadCatalog(); err != nil { // nouveau template publié ? (sinon on garde l'ancien)
		if s.Env.Log != nil {
			s.Env.Log("catalogue non rechargé : %v", err)
		}
	} else if !s.busy() {
		s.Env.PruneCache() // anciennes images supprimées du PC dès qu'une nouvelle version est publiée
	}
	// Nettoyage différé (bibliothèque et segments LAN de VMware Workstation, appliqués quand il est fermé)
	var vmwStatus map[string]bool
	if s.Env.Driver != nil {
		if d, err := s.Env.Driver("vmware"); err == nil && d != nil {
			if h, ok := d.(interface{ Housekeep() }); ok {
				h.Housekeep()
			}
			if st, ok := d.(interface{ WorkstationStatus() map[string]bool }); ok {
				vmwStatus = st.WorkstationStatus()
			}
		}
	}
	labs := []labInfo{} // jamais null : le JavaScript lit labs.length
	for _, n := range s.Env.List() {
		st, err := s.Env.LoadState(n)
		if err != nil {
			labs = append(labs, labInfo{Name: n, Hypervisor: "?", VMs: []string{}, Broken: true})
			continue
		}
		li := labInfo{Name: n, Hypervisor: st.Request.Hypervisor}
		for _, sp := range st.Specs {
			li.VMs = append(li.VMs, sp.Name)
		}
		labs = append(labs, li)
	}
	// Version 2 : l'environnement de chaque hyperviseur installé, avec l'état réel de ses VM
	hyps := s.Hypervisors()
	envs := map[string]deploy.EnvInfo{}
	for name, errMsg := range hyps {
		if errMsg == "" && s.Env.Driver != nil {
			envs[name] = s.Env.Info(name)
		}
	}
	old := []string{}
	for _, l := range labs {
		if !strings.HasPrefix(l.Name, "env-") {
			old = append(old, l.Name)
		}
	}
	writeJSON(w, map[string]any{"catalog": s.Env.CurrentCatalog(), "hypervisors": hyps, "labs": labs,
		"envs": envs, "old_labs": old, "server": s.sourceLabel(), "proxmox": proxmoxURL(s.Env.DataDir), "relais": s.relayConfigured(), "px_via": proxmoxVia(s.Env.DataDir), "release": serveur.PageVersion, "px_busy": s.proxmoxBusy(), "busy": s.busy(), "job": s.runningJob(), "host": hostinfo.Get(),
		"cache": s.Env.Cache(), "offline": s.Env.Offline(), "vmware": vmwStatus,
		// bandeau « nouvelle version du lanceur » quand le serveur en publie une plus récente
		"launcher": map[string]string{"version": s.Version, "latest": s.Env.CurrentCatalog().Launcher.Version}})
}

// runningJob : création de VM en cours (nil sinon), pour qu'une page rouverte reprenne son suivi
func (s *Server) runningJob() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if !j.Done && j.Kind == "" {
			return map[string]any{"id": j.ID, "names": j.Names, "recreate": j.Recreate}
		}
	}
	return nil
}

// busy : une création de VM est-elle en cours ? (une seule à la fois)
func (s *Server) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if !j.Done && j.Kind == "" {
			return true
		}
	}
	return false
}

// AutoQuitDue : le lanceur peut-il s'arrêter seul ? Oui quand plus aucune page n'est ouverte : page fermée depuis
// afterBye (le temps d'une actualisation), ou aucune nouvelle d'elle depuis idle (navigateur fermé brutalement). Jamais
// pendant une création, une installation de logiciel ou la configuration d'une VM Windows (le lanceur ouvre sa
// fenêtre à la fin), ni avant que la page se soit ouverte une première fois.
func (s *Server) AutoQuitDue(idle, afterBye time.Duration) bool {
	for _, st := range s.Env.Mon.All() {
		if !st.Done {
			return false
		}
	}
	if s.proxmoxBusy() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.seen {
		return false
	}
	for _, j := range s.jobs {
		if !j.Done {
			return false
		}
	}
	now := time.Now()
	if !s.bye.IsZero() && s.bye.After(s.lastSeen) && now.Sub(s.bye) > afterBye {
		return true
	}
	return now.Sub(s.lastSeen) > idle
}

// runScript : installer un logiciel (script du serveur) dans une VM existante. Une installation à la fois ; elle ne
// bloque pas la création de VM.
func (s *Server) runScript(w http.ResponseWriter, r *http.Request) {
	var req deploy.ScriptRequest
	if r.Method != "POST" {
		fail(w, 405, fmt.Errorf("POST attendu"))
		return
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	s.mu.Lock()
	for _, j := range s.jobs {
		if !j.Done && j.Kind == "script" {
			s.mu.Unlock()
			fail(w, 409, fmt.Errorf("une installation est déjà en cours : attendez qu'elle se termine"))
			return
		}
	}
	s.mu.Unlock()
	j := s.newJob()
	s.mu.Lock()
	j.Kind = "script"
	s.mu.Unlock()
	env := s.jobEnv(j)
	go func() {
		err := env.RunScript(req)
		s.mu.Lock()
		j.Done = true
		if err != nil {
			j.Error = err.Error()
		}
		s.mu.Unlock()
	}()
	writeJSON(w, map[string]string{"job": j.ID})
}

// /api/vms : ajoute une ou plusieurs VM à l'environnement d'un hyperviseur (tâche suivie par /api/job).
func (s *Server) addVMs(w http.ResponseWriter, r *http.Request) {
	var req deploy.AddRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	if s.busy() {
		fail(w, 409, fmt.Errorf("une création est déjà en cours : attendez qu'elle se termine"))
		return
	}
	j := s.newJob()
	s.mu.Lock()
	for _, v := range req.VMs {
		j.Names = append(j.Names, v.Name)
	}
	j.Recreate = req.Recreate
	s.mu.Unlock()
	env := s.jobEnv(j)
	go func() {
		err := env.AddVMs(req)
		s.mu.Lock()
		j.Done = true
		j.Canceled = errors.Is(err, deploy.ErrCanceled)
		if err != nil {
			j.Error = err.Error()
		}
		j.cancel()
		s.mu.Unlock()
	}()
	writeJSON(w, map[string]string{"job": j.ID})
}

// /api/vm/<hyperviseur>/<nom>/<start|stop|restart|destroy|resources>
// /api/status : avancement de la configuration de chaque VM Windows (nom de VM -> état). Aussi inclus dans /api/state.
func (s *Server) vmStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.Env.Mon.All())
}

// openCache : bouton « Ouvrir le dossier » (copier les images sur un autre PC).
func (s *Server) openCache(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || s.OpenFolder == nil {
		fail(w, 400, fmt.Errorf("ouverture du dossier impossible ici"))
		return
	}
	dir := s.Env.Cache().Dir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(w, 500, err)
		return
	}
	if err := s.OpenFolder(dir); err != nil {
		fail(w, 500, fmt.Errorf("%v (dossier : %s)", err, dir))
		return
	}
	writeJSON(w, map[string]string{"dir": dir})
}

// otherVM : VM créée hors de VM Factory. Actions permises : start, stop, show, adopt. Rien d'autre.
func (s *Server) otherVM(w http.ResponseWriter, r *http.Request) {
	var b struct {
		deploy.AdoptRequest
		Action string `json:"action"`
	}
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&b) != nil {
		fail(w, 400, fmt.Errorf("requête invalide"))
		return
	}
	var err error
	if b.Action == "adopt" {
		err = s.Env.Adopt(b.AdoptRequest)
	} else {
		err = s.Env.OtherAction(b.Hypervisor, b.ID, b.Action)
	}
	if err != nil {
		fail(w, 409, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "1"})
}

// prefs : préférences de l'interface (thème, langue, onglets…), gardées dans le dossier de données. Le navigateur
// ne peut pas les garder : le lanceur change de port à chaque lancement, donc d'« origine » pour le navigateur.
func (s *Server) prefs(w http.ResponseWriter, r *http.Request) {
	p := filepath.Join(s.Env.DataDir, "prefs.json")
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := map[string]string{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &cur)
	}
	if r.Method == "POST" {
		var upd map[string]string
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&upd) != nil {
			fail(w, 400, fmt.Errorf("requête invalide"))
			return
		}
		for k, v := range upd {
			if len(k) <= 40 && len(v) <= 200 && len(cur) < 100 {
				cur[k] = v
			}
		}
		b, _ := json.MarshalIndent(cur, "", "  ")
		_ = os.MkdirAll(s.Env.DataDir, 0o755)
		_ = os.WriteFile(p, b, 0o644)
	}
	writeJSON(w, cur)
}

// deleteImage : bouton poubelle d'une image (les VM existantes ne sont pas touchées).
func (s *Server) deleteImage(w http.ResponseWriter, r *http.Request) {
	var b struct{ ID, Version string }
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&b) != nil {
		fail(w, 400, fmt.Errorf("requête invalide"))
		return
	}
	if err := s.Env.DeleteImage(b.ID, b.Version); err != nil {
		fail(w, 409, err)
		return
	}
	writeJSON(w, s.Env.Cache())
}

// clearCache : bouton « Vider » (images téléchargées ; les VM existantes ne sont pas touchées).
func (s *Server) clearCache(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 400, fmt.Errorf("requête invalide"))
		return
	}
	if s.busy() {
		fail(w, 409, fmt.Errorf("une création de VM est en cours : réessayez quand elle sera terminée"))
		return
	}
	if err := s.Env.ClearCache(); err != nil {
		fail(w, 409, err)
		return
	}
	writeJSON(w, s.Env.Cache())
}

func (s *Server) vmAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/vm/"), "/")
	if r.Method != "POST" || len(parts) != 3 {
		fail(w, 400, fmt.Errorf("requête invalide"))
		return
	}
	if parts[2] == "resources" {
		var body struct {
			CPUs     int `json:"cpus"`
			MemoryMB int `json:"memory_mb"`
			DiskGB   int `json:"disk_gb"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			fail(w, 400, err)
			return
		}
		if err := s.Env.Reconfigure(parts[0], parts[1], body.CPUs, body.MemoryMB, body.DiskGB); err != nil {
			fail(w, 500, err)
			return
		}
		writeJSON(w, map[string]string{"ok": "1"})
		return
	}
	if err := s.Env.VMAction(parts[0], parts[1], parts[2]); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "1"})
}

// /api/router/relay : relais DHCP de pfSense après sa création ({hypervisor, relays: {réseau: IP ou ""}}).
// Réponse quand pfSense a confirmé (jusqu'à 2 minutes) ou quand la modification attend son prochain démarrage.
func (s *Server) routerRelay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Hypervisor string            `json:"hypervisor"`
		Relays     map[string]string `json:"relays"`
	}
	if r.Method != "POST" {
		fail(w, 405, fmt.Errorf("POST attendu"))
		return
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		fail(w, 400, err)
		return
	}
	if s.busy() {
		fail(w, 409, fmt.Errorf("une création de VM est en cours : réessayez quand elle sera terminée"))
		return
	}
	res, err := s.Env.SetRelay(body.Hypervisor, body.Relays)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, res)
}

// /api/router/dhcp : serveur DHCP de pfSense, réseau par réseau ({hypervisor, ranges: {réseau: {from, to}}}).
func (s *Server) routerDHCP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Hypervisor string                      `json:"hypervisor"`
		Ranges     map[string]deploy.DHCPRange `json:"ranges"`
	}
	if r.Method != "POST" {
		fail(w, 405, fmt.Errorf("POST attendu"))
		return
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		fail(w, 400, err)
		return
	}
	if s.busy() {
		fail(w, 409, fmt.Errorf("une création de VM est en cours : réessayez quand elle sera terminée"))
		return
	}
	res, err := s.Env.SetDHCP(body.Hypervisor, body.Ranges)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, res)
}

// /api/quit : ferme le lanceur (les VM continuent de tourner dans l'hyperviseur).
// Pendant une création : refusé, sauf avec ?force=1 (« Tout arrêter ») : la création est interrompue (téléchargement,
// copie du disque…), les VM en cours de création sont supprimées avec leurs fichiers, puis le lanceur s'arrête.
func (s *Server) quit(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || s.Quit == nil {
		fail(w, 400, fmt.Errorf("requête invalide"))
		return
	}
	if s.proxmoxBusy() && r.URL.Query().Get("force") != "1" {
		fail(w, 409, fmt.Errorf("une opération est en cours sur Proxmox, depuis ce PC : attendez qu'elle se termine avant de quitter"))
		return
	}
	if !s.busy() {
		writeJSON(w, map[string]string{"ok": "1"})
		s.Quit()
		return
	}
	if r.URL.Query().Get("force") != "1" {
		fail(w, 409, fmt.Errorf("une création de VM est en cours : attendez qu'elle se termine avant de quitter"))
		return
	}
	s.mu.Lock()
	for _, j := range s.jobs {
		if !j.Done && j.Kind == "" && j.cancel != nil {
			j.cancel()
		}
	}
	s.mu.Unlock()
	hv.AbortRunning() // copie du disque ou commande de l'hyperviseur en cours
	writeJSON(w, map[string]string{"ok": "1", "cleaning": "1"})
	go func() {
		// nettoyage par la tâche elle-même (VM du lot supprimées) ; 3 minutes au plus, puis arrêt quoi qu'il arrive
		for t := time.Now(); s.busy() && time.Since(t) < 3*time.Minute; {
			if !deploy.CleaningUp() {
				hv.AbortRunning() // commande lancée par la création après le premier arrêt (copie d'un disque…)
			}
			time.Sleep(200 * time.Millisecond)
		}
		s.Quit()
	}()
}

// jobEnv : environnement propre à une tâche (journal et progression), avec le catalogue du moment.
func (s *Server) jobEnv(j *Job) *deploy.Env {
	env := &deploy.Env{DataDir: s.Env.DataDir, Net: s.Env.Net, Catalog: s.Env.CurrentCatalog(), Driver: s.Env.Driver,
		Mon: s.Env.Mon, Quiet: s.Env.Quiet, Poll: s.Env.Poll, NoSignal: s.Env.NoSignal, MaxWait: s.Env.MaxWait}
	env.Log = func(f string, a ...any) { s.mu.Lock(); j.Logs = append(j.Logs, fmt.Sprintf(f, a...)); s.mu.Unlock() }
	env.Progress = func(what string, d, t int64) { s.mu.Lock(); j.Progress[what] = [2]int64{d, t}; s.mu.Unlock() }
	env.Ctx, j.cancel = context.WithCancel(context.Background())
	return env
}

// /api/job/cancel?id= : arrête le téléchargement des images d'une création. Sans effet une fois les images
// téléchargées (la création des VM va alors jusqu'au bout).
func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	j, ok := s.jobs[r.URL.Query().Get("id")]
	if ok && !j.Done && j.cancel != nil {
		j.cancel()
	}
	s.mu.Unlock()
	if r.Method != "POST" || !ok {
		fail(w, 400, fmt.Errorf("requête invalide"))
		return
	}
	writeJSON(w, map[string]string{"ok": "1"})
}

func (s *Server) newJob() *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := make([]byte, 6)
	rand.Read(b)
	j := &Job{ID: hex.EncodeToString(b), Progress: map[string][2]int64{}}
	s.jobs[j.ID] = j
	return j
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request) {
	var req model.LabRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	j := s.newJob()
	// Environnement propre à ce job (journal et progression), avec le catalogue du moment
	env := &deploy.Env{DataDir: s.Env.DataDir, Net: s.Env.Net, Catalog: s.Env.CurrentCatalog(), Driver: s.Env.Driver}
	env.Log = func(f string, a ...any) { s.mu.Lock(); j.Logs = append(j.Logs, fmt.Sprintf(f, a...)); s.mu.Unlock() }
	env.Progress = func(what string, d, t int64) { s.mu.Lock(); j.Progress[what] = [2]int64{d, t}; s.mu.Unlock() }
	go func() {
		_, err := env.Deploy(req, true)
		s.mu.Lock()
		j.Done = true
		if err != nil {
			j.Error = err.Error()
		}
		s.mu.Unlock()
	}()
	writeJSON(w, map[string]string{"job": j.ID})
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[r.URL.Query().Get("id")]
	if !ok {
		fail(w, 404, fmt.Errorf("tâche inconnue"))
		return
	}
	writeJSON(w, j)
}

// /api/lab/<nom>/<start|stop|destroy>
func (s *Server) labAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/lab/"), "/")
	if r.Method != "POST" || len(parts) != 2 {
		fail(w, 400, fmt.Errorf("requête invalide"))
		return
	}
	var err error
	switch parts[1] {
	case "start":
		err = s.Env.Start(parts[0])
	case "stop":
		err = s.Env.Stop(parts[0])
	case "destroy":
		err = s.Env.Destroy(parts[0])
	default:
		err = fmt.Errorf("action inconnue")
	}
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, map[string]string{"ok": "1"})
}

// proxmoxURL : adresse de VM Factory sur Proxmox (onglet « Proxmox »), vide si elle n'est pas réglée.
func proxmoxVia(dataDir string) string { st, _ := fetch.LoadSettings(dataDir); return st.Via() }
func proxmoxURL(dataDir string) string { st, _ := fetch.LoadSettings(dataDir); return st.Proxmox }
