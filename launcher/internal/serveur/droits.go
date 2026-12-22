package serveur

// Droits du jeton (étape 2d.9) : lus auprès de Proxmox, changés avec un compte administrateur.
//
//   - GET  /api/droits?srv=…            ce que le jeton peut faire (la page grise le reste) ;
//   - POST /api/serveurs/connexion      ajout d'un serveur, méthode A : connexion root, puis découverte ;
//   - POST /api/serveurs/preparer       … crée pool, rôles, compte, droits du niveau choisi et jeton, puis ajoute ;
//   - POST /api/serveurs/droits         change le niveau d'un serveur déjà ajouté (le jeton ne change pas).
//
// Le mot de passe administrateur n'est jamais écrit : il ouvre une session Proxmox (ticket) gardée en mémoire au
// plus 5 minutes, le temps de choisir les réglages, puis oubliée.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/pve"
)

const rightsTTL = time.Minute

type rightsEntry struct {
	r  pve.Rights
	at time.Time
}

type adminSession struct {
	c       *pve.Client
	url, fp string
	cluster string // nom du cluster, "" pour un Proxmox seul
	until   time.Time
}

type accessState struct {
	mu       sync.Mutex
	rights   map[string]rightsEntry
	sessions map[string]adminSession
}

func (s *Server) access() *accessState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.acc == nil {
		s.acc = &accessState{rights: map[string]rightsEntry{}, sessions: map[string]adminSession{}}
	}
	return s.acc
}

// rights : droits du serveur (gardés une minute), puis la lecture seule réglée dans la page : sur un serveur en
// lecture seule, tout ce qui écrit est grisé dans la page (et refusé, voir refuseReadOnly).
func (s *Server) rights(p Proxmox, fresh bool) pve.Rights {
	r := s.tokenRights(p, fresh)
	if p.Client.Config().ReadOnly {
		r.ReadOnly = true
		r.VMs, r.Update, r.BackupPool, r.BackupAll = false, false, false, false
		r.Power, r.Delete, r.ISOUpload, r.Create, r.AgentWrite, r.Snapshot, r.Rollback = false, false, false, false, false, false, false
	}
	return r
}

// tokenRights : droits du jeton (gardés une minute). Les anciens jetons à part (audit, mise à jour) comptent aussi.
func (s *Server) tokenRights(p Proxmox, fresh bool) pve.Rights {
	a := s.access()
	a.mu.Lock()
	e, ok := a.rights[p.ID]
	a.mu.Unlock()
	if ok && !fresh && time.Since(e.at) < rightsTTL {
		return e.r
	}
	cfg := p.Client.Config()
	var r pve.Rights
	if perms, err := p.Client.Permissions(); err == nil {
		r = pve.ComputeRights(perms, cfg.Pool, cfg.VMStorage, cfg.ISOStorage)
	} else {
		// Droits illisibles (Proxmox ancien ou injoignable) : rien n'est grisé, Proxmox refusera ce qui n'est pas permis
		r = pve.Rights{Audit: true, VMs: true, Update: true, BackupPool: true, BackupAll: true, Unverifiable: true,
			Power: true, Delete: true, ISOUpload: true, Create: true, AgentWrite: true, Snapshot: true, Rollback: true}
	}
	if _, ok := cfg.AuditConfig(); ok { // ancien jeton d'audit (2d) : lecture + sauvegarde de toutes les VM
		r.Audit, r.BackupPool, r.BackupAll = true, true, true
	}
	if _, ok := cfg.MajConfig(); ok { // ancien jeton de mise à jour (2d.4)
		r.Update = true
	}
	if !r.Unverifiable { // lecture ratée (Proxmox injoignable) : on réessaiera au prochain appel
		a.mu.Lock()
		a.rights[p.ID] = rightsEntry{r, time.Now()}
		a.mu.Unlock()
	}
	return r
}

func (s *Server) forgetRights(id string) {
	a := s.access()
	a.mu.Lock()
	delete(a.rights, id)
	a.mu.Unlock()
}

// dropLegacyTokens retire du fichier du serveur les anciens jetons d'audit et de mise à jour, s'il y en a.
func (s *Server) dropLegacyTokens(p Proxmox) (Proxmox, error) {
	cfg := p.Client.Config()
	if cfg.AuditTokenID == "" && cfg.MajTokenID == "" {
		return p, nil
	}
	cfg.AuditTokenID, cfg.AuditTokenSecret, cfg.MajTokenID, cfg.MajTokenSecret = "", "", "", ""
	if s.DataDir != "" {
		if err := pve.WriteConfig(filepath.Join(s.DataDir, "serveurs", p.ID+".toml"), cfg); err != nil {
			return p, err
		}
	}
	c := pve.New(cfg)
	s.replace(p.ID, c)
	s.forgetRights(p.ID)
	return Proxmox{ID: p.ID, Client: c}, nil
}

// auditCfg : configuration utilisée par l'audit : l'ancien jeton d'audit s'il existe, sinon le jeton du serveur
// s'il a le droit de lecture.
func (s *Server) auditCfg(p Proxmox) (pve.Config, bool) {
	if c, ok := p.Client.Config().AuditConfig(); ok {
		return c, true
	}
	return p.Client.Config(), s.rights(p, false).Audit
}

// rightsGet : GET /api/droits?srv=…
func (s *Server) rightsGet(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := s.find(r.URL.Query().Get("srv"))
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	fresh := r.URL.Query().Get("relire") == "1"
	rights := s.rights(p, fresh)
	if fresh { // « Relire les droits » après le script (méthode manuelle) : nouvel audit
		s.renewAudit(p)
	}
	writeJSON(w, rights)
}

type adminForm struct {
	Server   string `json:"srv"`
	URL      string `json:"url"`
	FP       string `json:"empreinte"`
	User     string `json:"utilisateur"`
	Password string `json:"motdepasse"`
	Code     string `json:"code"`
	Level    string `json:"niveau"`
	Session  string `json:"session"`
}

// adminConnect : POST /api/serveurs/connexion — méthode A, première étape de l'ajout d'un serveur.
func (s *Server) adminConnect(w http.ResponseWriter, r *http.Request, _ string) {
	var f adminForm
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	f.URL = pve.NormalizeURL(f.URL)
	if f.FP == "" {
		writeErr(w, http.StatusBadRequest, "empreinte du certificat absente : cliquez d'abord sur « Vérifier l'empreinte »")
		return
	}
	c, err := pve.AdminLogin(f.URL, f.FP, f.User, f.Password, f.Code)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, pve.ErrNeedTFA) {
			code = http.StatusPreconditionRequired
		}
		writeErr(w, code, err.Error())
		return
	}
	d, err := c.Discover()
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	a := s.access()
	a.mu.Lock()
	for k, v := range a.sessions { // ménage des sessions oubliées
		if time.Now().After(v.until) {
			delete(a.sessions, k)
		}
	}
	cl := c.ClusterName()
	a.sessions[id] = adminSession{c: c, url: f.URL, fp: f.FP, cluster: cl, until: time.Now().Add(5 * time.Minute)}
	a.mu.Unlock()
	writeJSON(w, map[string]interface{}{"session": id, "decouverte": d, "cluster": cl})
}

func (s *Server) takeSession(id string) (adminSession, bool) {
	a := s.access()
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.sessions[id]
	delete(a.sessions, id)
	return v, ok && time.Now().Before(v.until)
}

// adminPrepare : POST /api/serveurs/preparer — méthode A, deuxième étape : prépare le Proxmox puis ajoute le serveur.
func (s *Server) adminPrepare(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		serverForm
		Session string `json:"session"`
		Level   string `json:"niveau"`
	}
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	sess, ok := s.takeSession(f.Session)
	if !ok {
		writeErr(w, http.StatusBadRequest, "session administrateur expirée (5 min) : reconnectez-vous")
		return
	}
	f.URL, f.Fingerprint = sess.url, sess.fp
	cfg := f.config()
	user := pve.AccountFor(cfg.Node, sess.cluster != "")
	cfg.TokenID, cfg.TokenSecret = user+"!"+pve.ServiceToken, "à-venir"
	if cfg.Name == "" {
		writeErr(w, http.StatusBadRequest, "donnez un nom à ce serveur (ex. Atelier)")
		return
	}
	if err := cfg.Check(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := s.duplicate(cfg); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	// Le même jeton sert déjà à un serveur de la page (même nœud sous une autre adresse) : on le garde.
	same, reuse := s.sibling(cfg.URL, cfg.Fingerprint, cfg.TokenID)
	id, secret, err := sess.c.Prepare(pve.PrepareOptions{Level: f.Level, Pool: cfg.Pool, VMStorage: cfg.VMStorage,
		ISOStorage: cfg.ISOStorage, NewToken: !reuse, User: user})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "préparation du Proxmox : "+notAdmin(err))
		return
	}
	if reuse {
		secret = same.Client.Config().TokenSecret
		s.forgetRights(same.ID)
	}
	cfg.TokenID, cfg.TokenSecret = id, secret
	sid, err := s.saveServer(cfg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]string{"id": sid})
}

// rightsChange : POST /api/serveurs/droits — change le niveau d'un serveur avec un compte administrateur.
func (s *Server) rightsChange(w http.ResponseWriter, r *http.Request, _ string) {
	var f adminForm
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(f.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	cfg := p.Client.Config()
	user, _, _ := strings.Cut(cfg.TokenID, "!")
	if !pve.IsServiceUser(user) {
		writeErr(w, http.StatusBadRequest, "le jeton de ce serveur n'appartient pas à un compte de VM Factory"+
			" : retirez le serveur de la page, puis rajoutez-le (méthode automatique)")
		return
	}
	c, err := pve.AdminLogin(cfg.URL, cfg.Fingerprint, f.User, f.Password, f.Code)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, pve.ErrNeedTFA) {
			code = http.StatusPreconditionRequired
		}
		writeErr(w, code, err.Error())
		return
	}
	// Ancienne installation dans un cluster : un seul compte pour tous les nœuds. Changer ses droits changerait
	// ceux de tous les nœuds : on refuse, et on explique comment donner à ce nœud son propre compte.
	if cl := c.ClusterName(); cl != "" && user == pve.ServiceUser {
		writeErr(w, http.StatusConflict, "ce serveur utilise le compte "+pve.ServiceUser+", commun à tous les nœuds du cluster « "+cl+
			" » : changer ses droits changerait ceux de tous les nœuds. Retirez ce serveur de la page puis rajoutez-le "+
			"(méthode automatique) : il recevra son propre compte, "+pve.AccountFor(cfg.Node, true)+", avec ses propres droits.")
		return
	}
	if _, _, err := c.Prepare(pve.PrepareOptions{Level: f.Level, Pool: cfg.Pool, VMStorage: cfg.VMStorage,
		ISOStorage: cfg.ISOStorage, User: user}); err != nil {
		writeErr(w, http.StatusBadGateway, notAdmin(err))
		return
	}
	// Les droits sont désormais ceux du jeton unique : les anciens jetons à part (audit 2d, mise à jour 2d.4) ne
	// servent plus et ne doivent plus contourner le niveau choisi. On les retire du fichier du serveur ; ils
	// peuvent ensuite être supprimés dans Proxmox sans rien casser.
	if p, err = s.dropLegacyTokens(p); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	rights := s.rights(p, true)
	s.renewAudit(p) // nouveaux droits : nouvel audit
	writeJSON(w, rights)
}

// notAdmin : refus (403) pendant la préparation : le compte donné n'administre pas Proxmox. Message clair, avec la
// solution pour un Proxmox dont on n'est pas administrateur.
func notAdmin(err error) string {
	var ae *pve.APIError
	if errors.As(err, &ae) && ae.Status == http.StatusForbidden {
		return "ce compte n'est pas administrateur de ce Proxmox : la méthode automatique crée un compte, des rôles et un jeton, " +
			"ce qu'il n'a pas le droit de faire ; la préparation s'est arrêtée au premier refus. Sur un Proxmox que vous n'administrez pas, utilisez " +
			"« Faire manuellement » avec un jeton créé dans votre propre compte (" + err.Error() + ")"
	}
	return err.Error()
}
