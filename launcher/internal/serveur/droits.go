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

// rights : droits du serveur (gardés une minute). Les anciens jetons à part (audit, mise à jour) comptent aussi.
func (s *Server) rights(p Proxmox, fresh bool) pve.Rights {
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
		r = pve.ComputeRights(perms, cfg.Pool)
	} else {
		// Droits illisibles (Proxmox ancien ou injoignable) : rien n'est grisé, Proxmox refusera ce qui n'est pas permis
		r = pve.Rights{Audit: true, VMs: true, Update: true, BackupPool: true, BackupAll: true, Unverifiable: true}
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
	f.URL = strings.TrimRight(strings.TrimSpace(f.URL), "/")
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
	a.sessions[id] = adminSession{c: c, url: f.URL, fp: f.FP, until: time.Now().Add(5 * time.Minute)}
	a.mu.Unlock()
	writeJSON(w, map[string]interface{}{"session": id, "decouverte": d})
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
	cfg.TokenID, cfg.TokenSecret = pve.ServiceUser+"!"+pve.ServiceToken, "à-venir"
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
	id, secret, err := sess.c.Prepare(pve.PrepareOptions{Level: f.Level, Pool: cfg.Pool, VMStorage: cfg.VMStorage,
		ISOStorage: cfg.ISOStorage, NewToken: true})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "préparation du Proxmox : "+err.Error())
		return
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
	if !strings.HasPrefix(cfg.TokenID, pve.ServiceUser+"!") {
		writeErr(w, http.StatusBadRequest, "le jeton de ce serveur n'appartient pas au compte "+pve.ServiceUser+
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
	if _, _, err := c.Prepare(pve.PrepareOptions{Level: f.Level, Pool: cfg.Pool, VMStorage: cfg.VMStorage,
		ISOStorage: cfg.ISOStorage}); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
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
