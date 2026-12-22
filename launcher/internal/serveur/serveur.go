package serveur

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/pve"
)

//go:embed web/index.html web/en.json
var webFS embed.FS

const cookieName = "vmf_session"

// Proxmox : un serveur Proxmox déclaré dans <données>/serveurs/<id>.toml.
type Proxmox struct {
	ID     string
	Client *pve.Client
}

// Server : le serveur web.
type Server struct {
	Accounts *Accounts
	Sessions *Sessions
	Servers  []Proxmox // lue et modifiée sous mu (un serveur peut être ajouté ou retiré depuis la page)
	Jobs     *Jobs
	Version  string
	DataDir  string // dossier des données : les serveurs ajoutés depuis la page y sont enregistrés
	// NoLogin : pas de connexion demandée. Réservé au cas où le serveur n'écoute QUE ce PC (127.0.0.1) :
	// vmf-serveur refuse de l'activer s'il est joignable depuis le réseau.
	NoLogin bool
	// SetupCode : code exigé pour créer le premier compte quand le serveur est joignable depuis le réseau
	// (vide : pas de code, par exemple sur 127.0.0.1 ou quand un compte existe déjà).
	SetupCode string
	setupMu   sync.Mutex
	// ProjectDir : dossier du projet (tools/, agents/), pour fabriquer le CD d'outils des modèles.
	ProjectDir string
	audits     *auditCache
	updates    *majCache
	acc        *accessState
	mu         sync.RWMutex
}

// list : copie de la liste des serveurs.
func (s *Server) list() []Proxmox {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Proxmox(nil), s.Servers...)
}

// LoadServers lit tous les fichiers <données>/serveurs/*.toml (même format que proxmox.toml, plus
// « nom = "Mon Proxmox" »). Un fichier invalide est signalé sans empêcher les autres de fonctionner.
func LoadServers(dir string) ([]Proxmox, []error) {
	files, _ := filepath.Glob(filepath.Join(dir, "serveurs", "*.toml"))
	sort.Strings(files)
	var out []Proxmox
	var errs []error
	for _, f := range files {
		cfg, err := pve.LoadConfig(f)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		id := strings.TrimSuffix(filepath.Base(f), ".toml")
		out = append(out, Proxmox{ID: id, Client: pve.New(cfg)})
	}
	return out, errs
}

// Handler : toutes les adresses du serveur.
func (s *Server) Handler() http.Handler {
	if s.Jobs != nil && s.Jobs.OnDeleted == nil {
		s.Jobs.OnDeleted = s.forgetPfSense
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.page)
	mux.HandleFunc("/api/etat", s.api(false, s.state))
	mux.HandleFunc("/api/premier-compte", s.api(false, s.firstAccount))
	mux.HandleFunc("/api/connexion", s.api(false, s.login))
	mux.HandleFunc("/api/deconnexion", s.api(true, s.logout))
	mux.HandleFunc("/api/mot-de-passe", s.api(true, s.passwordSet))
	mux.HandleFunc("/api/serveurs", s.api(true, s.servers))
	mux.HandleFunc("/api/tableau", s.api(true, s.dashboard))
	mux.HandleFunc("/api/vm/creer", s.api(true, s.createVM))
	mux.HandleFunc("/api/serveurs/verifier", s.api(true, s.probeServer))
	mux.HandleFunc("/api/audit", s.api(true, s.audit))
	mux.HandleFunc("/api/modeles/cd", s.api(true, s.sendModelTools))
	mux.HandleFunc("/api/audit/sauvegarder", s.api(true, s.backupNow))
	mux.HandleFunc("/api/maj", s.api(true, s.updatesList))
	mux.HandleFunc("/api/maj/action", s.api(true, s.updatesAction))
	mux.HandleFunc("/api/droits", s.api(true, s.rightsGet))
	mux.HandleFunc("/api/disposition", s.api(true, s.layoutHandler))
	mux.HandleFunc("/api/serveurs/connexion", s.api(true, s.adminConnect))
	mux.HandleFunc("/api/serveurs/preparer", s.api(true, s.adminPrepare))
	mux.HandleFunc("/api/serveurs/droits", s.api(true, s.rightsChange))
	mux.HandleFunc("/api/serveurs/ajouter", s.api(true, s.addServer))
	mux.HandleFunc("/api/serveurs/retirer", s.api(true, s.removeServer))
	mux.HandleFunc("/api/serveurs/lecture-seule", s.api(true, s.readOnlySet))
	mux.HandleFunc("/api/serveurs/plage", s.api(true, s.rangeSet))
	mux.HandleFunc("/api/serveurs/pools-modeles", s.api(true, s.modelPoolsSet))
	mux.HandleFunc("/api/serveurs/ponts", s.api(true, s.bridgesList))
	mux.HandleFunc("/api/serveurs/console", s.api(true, s.consoleSet))
	mux.HandleFunc("/api/serveurs/pfsense-dhcp", s.api(true, s.pfDHCPSet))
	mux.HandleFunc("/api/serveurs/reseaux", s.api(true, s.networksSet))
	mux.HandleFunc("/api/serveurs/adopter", s.api(true, s.adoptSet))
	mux.HandleFunc("/api/serveurs/suppression", s.api(true, s.deleteSet))
	mux.HandleFunc("/api/vm/agent", s.api(true, s.guestAgent))
	mux.HandleFunc("/api/vm/annuler", s.api(true, s.cancelCreate))
	mux.HandleFunc("/api/vm/action", s.api(true, s.vmAction))
	mux.HandleFunc("/api/vm/instantanes", s.api(true, s.snapList))
	mux.HandleFunc("/api/vm/instantane", s.api(true, s.snapAction))
	return securityHeaders(mux)
}

// pageScriptHash : empreinte du script de la page. Seul CE script a le droit de s'exécuter : un script
// injecté (par un nom de VM piégé, par exemple) serait refusé par le navigateur.
var pageScriptHash = func() string {
	html, _ := webFS.ReadFile("web/index.html")
	s := string(html)
	i := strings.LastIndex(s, "<script>")
	j := strings.LastIndex(s, "</script>")
	if i < 0 || j < i {
		return "sha256-absent"
	}
	sum := sha256.Sum256([]byte(s[i+len("<script>") : j]))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}()

// securityHeaders : en-têtes de sécurité sur toutes les réponses. La page n'a le droit de charger
// que ses propres ressources (aucune police, image ou script externe : rien ne part vers des tiers).
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src '"+pageScriptHash+"'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, _ := webFS.ReadFile("web/index.html")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

// handler : une fonction de l'API ; account = compte connecté (vide si personne).
type handler func(w http.ResponseWriter, r *http.Request, account string)

// api enveloppe une fonction de l'API :
//   - en-tête « X-VMF: 1 » obligatoire : un autre site ne peut pas l'ajouter sans autorisation (CORS),
//     ce qui bloque les requêtes forgées depuis une page piégée ;
//   - session obligatoire si needLogin.
func (s *Server) api(needLogin bool, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-VMF") != "1" {
			writeErr(w, http.StatusForbidden, "requête refusée (en-tête X-VMF absent)")
			return
		}
		account := ""
		if s.NoLogin {
			// Sans connexion : on vérifie que la requête vise bien ce PC (protection contre un site piégé
			// qui ferait pointer son nom vers 127.0.0.1)
			if !isLoopbackHost(r.Host) {
				writeErr(w, http.StatusForbidden, "requête refusée : adresse inattendue")
				return
			}
			account = LocalAccount
		} else if c, err := r.Cookie(cookieName); err == nil {
			account, _ = s.Sessions.Get(c.Value)
		}
		if needLogin && account == "" {
			writeErr(w, http.StatusUnauthorized, "connexion nécessaire")
			return
		}
		h(w, r, account)
	}
}

// LocalAccount : nom affiché quand la connexion est désactivée.
const LocalAccount = "ce PC (sans connexion)"

// isLoopbackHost : vrai pour « 127.0.0.1:8443 », « localhost:8443 », « [::1]:8443 ».
func isLoopbackHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackListen : l'adresse d'écoute n'accepte-t-elle que ce PC ?
func IsLoopbackListen(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil || h == "" {
		return false // « :8443 » = toutes les adresses
	}
	return isLoopbackHost(h)
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"erreur": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v interface{}) error {
	if r.Method != http.MethodPost {
		return errors.New("méthode POST attendue")
	}
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(v)
}

func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) state(w http.ResponseWriter, r *http.Request, account string) {
	writeJSON(w, map[string]interface{}{
		"premierLancement": s.Accounts.Empty() && !s.NoLogin,
		"codeRequis":       s.Accounts.Empty() && !s.NoLogin && s.setupCode() != "",
		"sansConnexion":    s.NoLogin,
		"compte":           account,
		"version":          s.Version,
	})
}

type credentials struct {
	Name     string `json:"nom"`
	Password string `json:"motDePasse"`
	Code     string `json:"code,omitempty"` // code de première connexion
}

func (s *Server) openSession(w http.ResponseWriter, account string) error {
	tok, err := s.Sessions.Open(account)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: tok, Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	})
	return nil
}

// firstAccount : création du compte administrateur, possible UNIQUEMENT tant qu'aucun compte n'existe.
func (s *Server) firstAccount(w http.ResponseWriter, r *http.Request, _ string) {
	var c credentials
	if err := readJSON(w, r, &c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkSetupCode(c.Code); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.Accounts.Create(c.Name, c.Password, true); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.dropSetupCode()
	if err := s.openSession(w, c.Name); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"compte": c.Name})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request, _ string) {
	var c credentials
	if err := readJSON(w, r, &c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Accounts.Check(c.Name, c.Password, clientAddr(r)); err != nil {
		code := http.StatusUnauthorized
		if errors.Is(err, ErrLocked) {
			code = http.StatusTooManyRequests
		}
		writeErr(w, code, err.Error())
		return
	}
	if err := s.openSession(w, c.Name); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"compte": c.Name})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, _ string) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.Sessions.Close(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, map[string]bool{"ok": true})
}

// passwordSet change le mot de passe du compte connecté (l'actuel est exigé) et ferme ses autres sessions.
func (s *Server) passwordSet(w http.ResponseWriter, r *http.Request, account string) {
	var q struct {
		Old string `json:"actuel"`
		New string `json:"nouveau"`
	}
	if err := readJSON(w, r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.NoLogin {
		writeErr(w, http.StatusBadRequest, "aucun compte n'est utilisé sur ce PC")
		return
	}
	if err := s.Accounts.SetPassword(account, q.Old, q.New, clientAddr(r)); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrLocked) {
			code = http.StatusTooManyRequests
		}
		writeErr(w, code, err.Error())
		return
	}
	if c, err := r.Cookie(cookieName); err == nil {
		s.Sessions.CloseOthers(account, c.Value)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// serverInfo : un serveur Proxmox vu par la page (jamais le jeton ni son secret).
type serverInfo struct {
	ID      string `json:"id"`
	Name    string `json:"nom"`
	Node    string `json:"noeud"`
	OK      bool   `json:"joignable"`
	Version string `json:"version"`
	Error   string `json:"erreur,omitempty"`
	RO      bool   `json:"lecture_seule,omitempty"`
}

func (s *Server) servers(w http.ResponseWriter, r *http.Request, _ string) {
	servers := s.list()
	out := make([]serverInfo, len(servers))
	var wg sync.WaitGroup
	for i, p := range servers {
		wg.Add(1)
		go func(i int, p Proxmox) {
			defer wg.Done()
			cfg := p.Client.Config()
			info := serverInfo{ID: p.ID, Name: cfg.Name, Node: cfg.Node, RO: cfg.ReadOnly}
			if v, err := p.Client.Version(); err != nil {
				info.Error = err.Error()
				var ae *pve.APIError
				info.OK = errors.As(err, &ae) // refus de Proxmox : il répond, donc joignable
			} else {
				info.OK, info.Version = true, v
			}
			out[i] = info
		}(i, p)
	}
	wg.Wait()
	writeJSON(w, out)
}

func (s *Server) find(id string) (Proxmox, bool) {
	for _, p := range s.list() {
		if p.ID == id {
			return p, true
		}
	}
	return Proxmox{}, false
}

type vmRow struct {
	VMID   int      `json:"vmid"`
	Name   string   `json:"nom"`
	Status string   `json:"etat"`
	IPs    []string `json:"ips"`
	Busy   bool     `json:"occupee,omitempty"` // une opération est en cours sur cette VM
	// Adopted : VM hors de la plage confiée une à une à VM Factory (bouton « Adopter »)
	Adopted bool `json:"adoptee,omitempty"`
	// Modèles : famille reconnue, ou raison pour laquelle on ne peut pas encore s'en servir.
	Family   string `json:"famille,omitempty"`
	Desktop  bool   `json:"bureau,omitempty"`
	Unusable string `json:"indisponible,omitempty"`
	Pool     string `json:"pool,omitempty"` // modèle ou VM d'un autre pool (vide : pool principal, ou aucun)
	// OutPool : VM qui n'est pas dans le pool de VM Factory (seulement présentée, ou adoptée)
	OutPool bool `json:"hors_pool,omitempty"`
	// Agent : VM allumée sans agent invité : « option » (désactivé dans Proxmox) ou « muet » (absent ou arrêté dans la VM)
	Agent string `json:"agent,omitempty"`
	// DeleteOK : suppression activée par l'utilisateur pour cette VM hors du pool
	DeleteOK bool `json:"suppression,omitempty"`
}

// dashboard : tout ce qu'affiche le tableau de bord d'un serveur, lu en parallèle.
// Une lecture en échec (droit manquant, par exemple) est signalée dans « erreurs » sans bloquer le reste.
func (s *Server) dashboard(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := s.find(r.URL.Query().Get("srv"))
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	c := p.Client
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		errs        []string
		node        *pve.NodeStatus
		stor        *pve.StorageStatus
		nodeRefused bool
		guests      []pve.Guest
		tasks       []pve.Task
	)
	fail := func(what string, err error) {
		mu.Lock()
		errs = append(errs, what+" : "+err.Error())
		mu.Unlock()
	}
	wg.Add(4)
	go func() {
		defer wg.Done()
		if v, err := c.NodeStatus(); err != nil {
			var ae *pve.APIError
			if errors.As(err, &ae) && ae.Status == http.StatusForbidden {
				mu.Lock()
				nodeRefused = true // compte limité (sans Sys.Audit) : normal, les jauges l'indiquent sans bandeau d'erreur
				mu.Unlock()
			} else {
				fail("état du nœud", err)
			}
		} else {
			node = &v
		}
	}()
	go func() {
		defer wg.Done()
		if v, err := c.StorageStatus(); err != nil {
			fail("stockage", err)
		} else {
			stor = &v
		}
	}()
	go func() {
		defer wg.Done()
		if v, err := c.Guests(); err != nil {
			fail("VM du pool", err)
		} else {
			guests = v
		}
	}()
	go func() {
		defer wg.Done()
		if v, err := c.Tasks(50); err != nil {
			fail("tâches", err)
		} else {
			tasks = ownTasks(v, c.Config(), 8)
		}
	}()
	wg.Wait()

	cfg := c.Config()
	reach, version := serverReach(c, node)
	c.LiveStatus(guests, 3*time.Second)
	busy := s.Jobs.Busy(p.ID)
	ips := s.poolIPs(p.ID, c, guests, busy)
	cfg = s.pruneAdopted(p, cfg, guests)
	vms, models, outside, others := []vmRow{}, []vmRow{}, []vmRow{}, []vmRow{}
	otherPools := map[string]bool{} // pools où des modèles sont visibles, proposés comme pools de modèles
	for _, g := range guests {
		if !c.OnNode(g) { // cluster : seulement les VM du nœud de ce serveur
			continue
		}
		if g.Pool != cfg.Pool {
			if g.Template == 1 && g.Pool != "" {
				otherPools[g.Pool] = true
			}
			if g.Template == 1 && !cfg.IsModelPool(g.Pool) || g.Type == "lxc" {
				continue
			}
			if g.Template != 1 && !cfg.HasAdopted(g.VMID) { // VM existante, hors de VM Factory : présentée à part
				others = append(others, vmRow{VMID: g.VMID, Name: g.Name, Status: g.Status, Pool: g.Pool, OutPool: true})
				continue
			}
		}
		if g.Type == "lxc" { // conteneur rangé dans le pool : VM Factory ne gère que des VM
			continue
		}
		l := vmRow{VMID: g.VMID, Name: g.Name, Status: g.Status, IPs: ips[g.VMID], Busy: busy[g.VMID]}
		if g.Template == 1 {
			if f, err := Family(g.Name); err != nil {
				l.Unusable = err.Error()
			} else {
				l.Family, l.Desktop = f, Desktop(g.Name)
			}
			if g.Pool != cfg.Pool {
				l.Pool = g.Pool
			}
			models = append(models, l)
		} else if !cfg.InScope(g.VMID) {
			// VM du pool hors de la plage de VM Factory : seulement présentée (VM Factory n'y touche pas)
			outside = append(outside, vmRow{VMID: g.VMID, Name: g.Name, Status: g.Status})
		} else {
			l.OutPool = g.Pool != cfg.Pool
			if !busy[g.VMID] {
				l.Agent = agentMissing(p.ID, g)
			}
			l.Adopted = l.OutPool || g.VMID < cfg.VMIDMin || g.VMID > cfg.VMIDMax
			if l.OutPool {
				l.Pool, l.DeleteOK = g.Pool, cfg.CanDelete(g)
			}
			vms = append(vms, l)
		}
	}
	sort.SliceStable(vms, func(a, b int) bool { return !vms[a].OutPool && vms[b].OutPool }) // VM du pool d'abord
	if tasks == nil {
		tasks = []pve.Task{}
	}
	writeJSON(w, map[string]interface{}{
		"serveur": map[string]interface{}{"id": p.ID, "nom": cfg.Name, "noeud": cfg.Node, "pool": cfg.Pool,
			"plage": fmt.Sprintf("%d–%d", cfg.VMIDMin, cfg.VMIDMax), "url": cfg.URL, "url_console": cfg.ConsoleURL, "pont": cfg.WANBridge,
			"stockage_vm": cfg.VMStorage, "stockage_iso": cfg.ISOStorage, "compte_modele": cfg.ModelUser, "vmid_max": cfg.VMIDMax,
			"compte": strings.SplitN(cfg.TokenID, "!", 2)[0], "lecture_seule": cfg.ReadOnly},
		"noeud":         node,
		"noeud_refuse":  nodeRefused,
		"joignable":     reach,
		"version":       version,
		"stockage":      stor,
		"vms":           vms,
		"hors_plage":    outside,
		"autres":        others,
		"modeles":       models,
		"reseaux":       internalNets(cfg, guests),
		"pfsense":       pfSenseTabs(cfg, guests, ips),
		"pools_modeles": map[string]interface{}{"choisis": modelPools(cfg), "visibles": sortedKeys(otherPools)},
		"taches":        tasks,
		"erreurs":       errs,
		"travaux":       s.Jobs.Snapshot(p.ID),
		"audit":         s.auditSummary(p),
		"droits":        s.rights(p, false),
		"lu_a":          time.Now().Format("15:04:05"),
	})
}

// serverReach : Proxmox répond-il ? Un refus (403, droit manquant comme Sys.Audit pour un compte limité) est une
// réponse : le serveur est joignable. Seule une absence de réponse (réseau, VPN, serveur éteint) le rend injoignable.
func serverReach(c *pve.Client, node *pve.NodeStatus) (bool, string) {
	if node != nil {
		return true, node.Version
	}
	v, err := c.Version()
	if err == nil {
		return true, v
	}
	var ae *pve.APIError
	return errors.As(err, &ae), ""
}

// createVM : formulaire « Créer une VM ». La création continue en arrière-plan ; la page suit son avancement.
func (s *Server) createVM(w http.ResponseWriter, r *http.Request, account string) {
	var req CreateRequest
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(req.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	if s.refuseReadOnly(w, p) {
		return
	}
	// Jeton sans droit d'envoyer d'ISO (ex. compte personnel sur un Proxmox qu'on n'administre pas) : réglages par
	// l'agent invité de la VM, si le jeton peut y écrire.
	if rt := s.rights(p, false); !rt.ISOUpload && rt.AgentWrite {
		var err error
		if req.agentScript, err = s.projectFile("agents/linux/lab-init.sh"); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		req.viaAgent = true
	}
	if req.Network != "" {
		req.reserved = s.takenIPs(p)
	}
	id := p.ID
	req.onRouter = func(vmid int, pf pve.PfSense) { // pfSense prêt : noté dans le fichier du serveur
		if q, ok := s.find(id); ok {
			cfg := q.Client.Config()
			keep := map[int]pve.PfSense{}
			if guests, err := q.Client.Guests(); err == nil { // pfSense supprimés entre-temps : oubliés
				for g := range livePfSenses(cfg, guests) {
					keep[g] = cfg.PfSenses[g]
				}
			}
			keep[vmid] = pf // après : un ancien pfSense de même numéro, supprimé hors de VM Factory, est remplacé
			cfg.PfSenses = keep
			_, _ = s.storeConfig(id, cfg)
		}
	}
	job, err := s.Jobs.Create(p, account, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, job)
}

// cancelCreate annule une création en attente (ou toutes : id absent). Celles déjà commencées continuent.
func (s *Server) cancelCreate(w http.ResponseWriter, r *http.Request, _ string) {
	var q struct {
		Server string `json:"srv"`
		ID     int    `json:"id"`
	}
	if err := readJSON(w, r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]int{"annulees": s.Jobs.CancelWaiting(q.Server, q.ID)})
}

// onlyIn : numéros de ids présents dans keep.
func onlyIn(ids, keep []int) []int {
	out := []int{}
	for _, id := range ids {
		for _, k := range keep {
			if id == k {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// pruneAdopted : une VM adoptée puis supprimée dans Proxmox est oubliée ; sinon une autre VM créée plus tard avec le même
// numéro serait confiée à VM Factory sans que personne ne l'ait demandé.
func (s *Server) pruneAdopted(p Proxmox, cfg pve.Config, guests []pve.Guest) pve.Config {
	if len(cfg.Adopted) == 0 || len(guests) == 0 { // liste vide : lecture en échec, on ne conclut rien
		return cfg
	}
	seen := map[int]bool{}
	for _, g := range guests {
		seen[g.VMID] = true
	}
	keep := []int{}
	for _, id := range cfg.Adopted {
		if seen[id] {
			keep = append(keep, id)
		}
	}
	if len(keep) != len(cfg.Adopted) {
		cfg.Adopted = keep
		cfg.DeleteOK = onlyIn(cfg.DeleteOK, keep)
		_, _ = s.storeConfig(p.ID, cfg)
	}
	return cfg
}

// takenIPs : adresses déjà prises sur les réseaux internes du serveur, par pont : adresses fixes notées dans les VM
// du pool (même éteintes) et adresses vues par l'agent invité (cache du tableau de bord) dans le réseau du pont.
func (s *Server) takenIPs(p Proxmox) map[string][]string {
	c := p.Client
	cfg := c.Config()
	guests, err := c.Guests()
	if err != nil {
		return map[string][]string{}
	}
	var ids []int
	for _, g := range guests {
		if g.Pool == cfg.Pool && g.Template != 1 && c.OnNode(g) {
			ids = append(ids, g.VMID)
		}
	}
	out := map[string][]string{}
	for net, ips := range c.NotedIPs(ids) {
		if b := cfg.Bridges[net]; b != "" { // notes des versions 2i.1 à 2i.6 : nom du réseau du plan
			net = b
		}
		out[net] = append(out[net], ips...)
	}
	nets := internalNets(cfg, guests)
	ipCacheMu.Lock()
	defer ipCacheMu.Unlock()
	for _, id := range ids { // VM existantes seulement (pas celles supprimées hors de VM Factory)
		e := ipCache[fmt.Sprintf("%s/%d", p.ID, id)]
		for _, ip := range e.ips {
			for _, n := range nets {
				if n.CIDR != "" && inCIDR(ip, n.CIDR) {
					out[n.Bridge] = append(out[n.Bridge], ip)
				}
			}
		}
	}
	return out
}

// labAction : Démarrer, Arrêter ou Supprimer une VM de VM Factory.
func (s *Server) vmAction(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Server string `json:"srv"`
		VMID   int    `json:"vmid"`
		Action string `json:"action"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(req.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	if s.refuseReadOnly(w, p) {
		return
	}
	job, err := s.Jobs.Action(p, account, req.VMID, req.Action)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, job)
}

// snapList : instantanés d'une VM de VM Factory.
func (s *Server) snapList(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Server string `json:"srv"`
		VMID   int    `json:"vmid"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(req.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	list, err := p.Client.Snapshots(req.VMID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]interface{}{"instantanes": list})
}

// snapAction : créer un instantané, revenir à un instantané ou en supprimer un.
func (s *Server) snapAction(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Server string `json:"srv"`
		VMID   int    `json:"vmid"`
		Action string `json:"action"`
		Name   string `json:"nom"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(req.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	if s.refuseReadOnly(w, p) {
		return
	}
	job, err := s.Jobs.SnapAction(p, account, req.VMID, req.Action, req.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, job)
}

// ownTasks ne garde que les tâches de VM Factory : celles lancées par son compte, ou qui portent sur
// un numéro de sa plage. Les tâches de vos autres VM (visibles grâce au droit d'audit du nœud) restent cachées.
func ownTasks(all []pve.Task, cfg pve.Config, max int) []pve.Task {
	user := cfg.TokenID
	if i := strings.Index(user, "!"); i > 0 {
		user = user[:i]
	}
	out := []pve.Task{}
	for _, t := range all {
		id, err := strconv.Atoi(t.ID)
		mine := strings.HasPrefix(t.User, user) || (err == nil && cfg.InScope(id))
		if mine && len(out) < max {
			out = append(out, t)
		}
	}
	return out
}

// EnsureDataDir crée le dossier des données (droits 700) et son sous-dossier « serveurs ».
func EnsureDataDir(dir string) error {
	if err := os.MkdirAll(filepath.Join(dir, "serveurs"), 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// Adresses IP des VM (lues par l'agent invité) gardées 30 s : le tableau de bord, relu toutes les quelques
// secondes, n'interroge pas l'agent à chaque fois, et jamais pendant une opération sur la VM (vérification,
// mise à jour…), pour laisser le canal de l'agent à cette opération.
const ipCacheTTL = 30 * time.Second

type ipEntry struct {
	ips []string
	at  time.Time
	why string // sans adresse : raison donnée par l'agent invité (pve.AgentWhy)
}

var (
	ipCacheMu sync.Mutex
	ipCache   = map[string]ipEntry{}
)

// dropIPs : oublie les adresses vues d'une VM (supprimée, ou nouvelle VM qui reprend un numéro) : sinon elles
// passeraient pour déjà prises, et s'afficheraient pour la nouvelle VM pendant sa création.
func dropIPs(srv string, vmid int) {
	ipCacheMu.Lock()
	delete(ipCache, fmt.Sprintf("%s/%d", srv, vmid))
	ipCacheMu.Unlock()
}

func (s *Server) poolIPs(srv string, c *pve.Client, guests []pve.Guest, busy map[int]bool) map[int][]string {
	now := time.Now()
	out := map[int][]string{}
	var ask []pve.Guest
	ipCacheMu.Lock()
	for _, g := range guests {
		if g.Status != "running" { // rallumée, son adresse sera redemandée
			delete(ipCache, fmt.Sprintf("%s/%d", srv, g.VMID))
			continue
		}
		e, ok := ipCache[fmt.Sprintf("%s/%d", srv, g.VMID)]
		ttl := ipCacheTTL
		if len(e.ips) == 0 {
			ttl = 3 * time.Second // pas encore d'adresse (VM qui démarre) : redemandée plus tôt
		}
		if ok && (busy[g.VMID] || now.Sub(e.at) < ttl) {
			out[g.VMID] = e.ips
		} else if !busy[g.VMID] {
			ask = append(ask, g)
		}
	}
	ipCacheMu.Unlock()
	if len(ask) == 0 {
		return out
	}
	fresh, why := c.PoolIPs(ask, 4*time.Second)
	ipCacheMu.Lock()
	defer ipCacheMu.Unlock()
	for _, g := range ask {
		ips := fresh[g.VMID]
		ipCache[fmt.Sprintf("%s/%d", srv, g.VMID)] = ipEntry{ips, now, why[g.VMID]}
		if len(ips) > 0 {
			out[g.VMID] = ips
		}
	}
	return out
}

// agentMissing : pourquoi l'agent invité d'une VM allumée ne répond pas ("" : il répond, ou on ne sait pas encore). Une VM
// dont l'agent est muet démarre peut-être encore : on attend trois minutes avant de le dire.
func agentMissing(srv string, g pve.Guest) string {
	ipCacheMu.Lock()
	why := ipCache[fmt.Sprintf("%s/%d", srv, g.VMID)].why
	ipCacheMu.Unlock()
	if g.Status != "running" || why == pve.AgentMute && g.Uptime < 180 {
		return ""
	}
	return why
}

// forgetPfSense : une VM supprimée n'est plus un pfSense (son numéro peut resservir à une autre VM).
func (s *Server) forgetPfSense(srv string, vmid int) {
	s.majs().drop(srv, vmid)
	dropIPs(srv, vmid)
	p, ok := s.find(srv)
	if !ok {
		return
	}
	cfg := p.Client.Config()
	if _, was := cfg.PfSenses[vmid]; !was {
		return
	}
	keep := map[int]pve.PfSense{}
	for id, pf := range cfg.PfSenses {
		if id != vmid {
			keep[id] = pf
		}
	}
	cfg.PfSenses = keep
	_, _ = s.storeConfig(srv, cfg)
}
