package serveur

// Audit des serveurs Proxmox (étape 2d) : résultats gardés en mémoire, relancés toutes les 30 minutes,
// configuration du jeton d'audit depuis la page, et la seule action directe : « Sauvegarder maintenant ».

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"vmfactory/launcher/internal/pve"
)

// AuditEvery : intervalle de la relance automatique.
const AuditEvery = 30 * time.Minute

type auditCache struct {
	mu      sync.Mutex
	reports map[string]pve.Report // par identifiant de serveur
	running map[string]bool
}

func (s *Server) cache() *auditCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.audits == nil {
		s.audits = &auditCache{reports: map[string]pve.Report{}, running: map[string]bool{}}
	}
	return s.audits
}

// runAudit lance l'audit d'un serveur (un seul à la fois par serveur) et garde le résultat.
func (s *Server) runAudit(p Proxmox) (pve.Report, error) {
	cfg, full := s.auditCfg(p)
	if !full { // compte limité : audit réduit aux cases lisibles avec ses droits (lectures seulement)
		cfg = p.Client.Config()
	}
	ac := s.cache()
	ac.mu.Lock()
	if ac.running[p.ID] {
		// Un audit est déjà en cours (relance automatique, changement de droits) : on attend son résultat
		ac.mu.Unlock()
		for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			ac.mu.Lock()
			running, r := ac.running[p.ID], ac.reports[p.ID]
			ac.mu.Unlock()
			if !running {
				return r, nil
			}
		}
		ac.mu.Lock()
		r := ac.reports[p.ID]
		ac.mu.Unlock()
		return r, nil
	}
	ac.running[p.ID] = true
	ac.mu.Unlock()

	r := pve.New(cfg).Audit(time.Now())
	if !full {
		r = r.Readable()
	}

	ac.mu.Lock()
	ac.reports[p.ID] = r
	delete(ac.running, p.ID)
	ac.mu.Unlock()
	return r, nil
}

var errNoAuditToken = errors.New("jeton d'audit non configuré pour ce serveur")

// renewAudit : les droits du jeton ont changé : le dernier rapport ne vaut plus, un nouvel audit est lancé tout de
// suite (en arrière-plan ; la page affichera le nouveau dès qu'il est prêt).
func (s *Server) renewAudit(p Proxmox) {
	ac := s.cache()
	ac.mu.Lock()
	delete(ac.reports, p.ID)
	ac.mu.Unlock()
	go func() {
		_, _ = s.runAudit(p)
	}()
}

// lastAudit : dernier résultat connu (sans relancer).
func (s *Server) lastAudit(id string) (pve.Report, bool) {
	ac := s.cache()
	ac.mu.Lock()
	defer ac.mu.Unlock()
	r, ok := ac.reports[id]
	return r, ok
}

// StartAuditLoop relance l'audit de tous les serveurs équipés d'un jeton d'audit, maintenant puis à intervalle
// régulier : le « ! » du bouton Audit apparaît sans avoir à ouvrir l'audit.
func (s *Server) StartAuditLoop(every time.Duration) {
	go func() {
		for {
			for _, p := range s.list() {
				if s.auditDue(p.ID, every) {
					_, _ = s.runAudit(p)
				}
			}
			time.Sleep(time.Minute)
		}
	}()
}

// auditRetry : délai avant de refaire un audit dont aucune case n'a pu être lue (Proxmox injoignable).
const auditRetry = time.Minute

// auditDue : faut-il refaire l'audit de ce serveur ? Jamais fait, trop ancien, ou fait pendant que Proxmox était
// injoignable (refait au bout d'une minute, au lieu de garder 30 min un rapport vide).
func (s *Server) auditDue(id string, every time.Duration) bool {
	rep, ok := s.lastAudit(id)
	return !ok || time.Since(rep.At) > every || (rep.Unreachable && time.Since(rep.At) > auditRetry)
}

// auditSummary : ce que le tableau de bord doit savoir de l'audit (configuré ? cases critiques ?).
func (s *Server) auditSummary(p Proxmox) map[string]interface{} {
	_, configured := s.auditCfg(p)
	last, have := s.lastAudit(p.ID)
	if !configured && have && len(last.Checks) > 0 { // audit réduit aux cases lisibles
		configured = true
	}
	out := map[string]interface{}{"configure": configured, "critique": false, "critiques": []string{}}
	if r := last; have && configured {
		out["critique"] = r.Critical
		// cases critiques : la page n'affiche le « ! » que si l'une d'elles n'est pas masquée
		ids := []string{}
		for _, c := range r.Checks {
			if c.Level == pve.LevelCritical {
				ids = append(ids, c.ID)
			}
		}
		out["critiques"] = ids
		out["le"] = r.At.Format("15:04")
	}
	return out
}

// audit : GET /api/audit?srv=…[&relancer=1] — dernier résultat (de moins de 30 min) ou nouvel audit.
func (s *Server) audit(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := s.find(r.URL.Query().Get("srv"))
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	rep, ok := s.lastAudit(p.ID)
	_, full := s.auditCfg(p)
	// droits changés depuis le dernier rapport (réduit alors que tout est lisible, ou l'inverse) : on le refait
	if !ok || rep.Partial == full || r.URL.Query().Get("relancer") == "1" || s.auditDue(p.ID, AuditEvery) {
		var err error
		if rep, err = s.runAudit(p); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if rep.Partial && len(rep.Checks) == 0 { // compte limité qui ne peut lire aucune case
		writeJSON(w, map[string]interface{}{"configure": false, "serveur": p.Client.Config().Name, "noeud": p.Client.Config().Node})
		return
	}
	cfg := p.Client.Config()
	writeJSON(w, map[string]interface{}{"configure": true, "rapport": rep, "le": rep.At.Format("02/01/2006 à 15:04"),
		"url": cfg.URL, "noeud": cfg.Node, "serveur": cfg.Name, "travaux": s.Jobs.Snapshot(p.ID)})
}

// testGet : petite lecture de contrôle avec un client donné.
func testGet(c *pve.Client, path string, v interface{}) error {
	_, err := c.Raw(http.MethodGet, path, nil)
	return err
}

// replace : nouveau client pour un serveur (configuration modifiée).
func (s *Server) replace(id string, c *pve.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Servers {
		if s.Servers[i].ID == id {
			s.Servers[i].Client = c
		}
	}
}

// backupNow : POST /api/audit/sauvegarder — sauvegarde unique d'une VM signalée « sans sauvegarde » par l'audit.
func (s *Server) backupNow(w http.ResponseWriter, r *http.Request, account string) {
	var f struct {
		Server  string `json:"srv"`
		VMID    int    `json:"vmid"`
		Storage string `json:"stockage"`
	}
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(f.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	if s.refuseReadOnly(w, p) {
		return
	}
	cfg, ok := s.auditCfg(p)
	if !ok {
		writeErr(w, http.StatusBadRequest, errNoAuditToken.Error())
		return
	}
	// Garde-fou : seulement une VM listée par le dernier audit, vers un stockage de sauvegarde qu'il a vu.
	rep, _ := s.lastAudit(p.ID)
	name, found, storeOK := "", false, false
	for _, ch := range rep.Checks {
		if ch.ID != "sans-sauvegarde" {
			continue
		}
		for _, v := range ch.VMs {
			if v.VMID == f.VMID {
				name, found = v.Name, true
			}
		}
		for _, st := range ch.Stores {
			storeOK = storeOK || st == f.Storage
		}
	}
	if !found || !storeOK {
		writeErr(w, http.StatusBadRequest, "VM ou stockage absent du dernier audit : relancez l'audit")
		return
	}
	if name == "" {
		name = "VM"
	}
	c := pve.New(cfg)
	job, err := s.Jobs.Run(p.ID, account, "sauvegarder", fmt.Sprintf("%s (%d)", name, f.VMID), f.VMID,
		"sauvegarde vers "+f.Storage+" (quelques minutes)", "sauvegarde terminée sur "+f.Storage,
		func() error { return c.BackupNow(f.VMID, f.Storage) })
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, job)
}
