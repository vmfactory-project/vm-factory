package serveur

// Mise à jour des VM du pool (étape 2d.4), affichée dans l'onglet Audit.
//
// Le jeton de mise à jour (vmfactory-maj@pve) sert à TOUT ce qui touche l'intérieur des VM : vérifier, instantané,
// mettre à jour. Démarrer et arrêter une VM éteinte passent par le jeton principal, comme les boutons de « Mes VM ».
// Le navigateur ne fournit qu'un numéro de VM et deux cases à cocher : les commandes sont fixes (pve/maj.go).

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"vmfactory/launcher/internal/pve"
)

type majCache struct {
	mu   sync.Mutex
	info map[string]map[int]pve.UpdateInfo // serveur -> VM -> dernier état connu
}

func (s *Server) majs() *majCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updates == nil {
		s.updates = &majCache{info: map[string]map[int]pve.UpdateInfo{}}
	}
	return s.updates
}

func (m *majCache) get(srv string, vmid int) (pve.UpdateInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i, ok := m.info[srv][vmid]
	return i, ok
}

// drop : VM supprimée ; son numéro peut resservir à une autre VM, qui n'hérite pas de son état.
func (m *majCache) drop(srv string, vmid int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.info[srv], vmid)
}

func (m *majCache) set(srv string, i pve.UpdateInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.info[srv] == nil {
		m.info[srv] = map[int]pve.UpdateInfo{}
	}
	m.info[srv][i.VMID] = i
}

var errNoMajToken = errors.New("droit manquant : accordez au jeton le niveau « Création et gestion des VM de VM Factory » (bouton Droits du jeton)")

// majClient : client qui lance les commandes dans les VM : l'ancien jeton de mise à jour (2d.4) s'il existe,
// sinon le jeton du serveur, s'il en a le droit (niveau « vmfactory » ou plus).
func (s *Server) majClient(p Proxmox) (*pve.Client, error) {
	if cfg, ok := p.Client.Config().MajConfig(); ok {
		return pve.New(cfg), nil
	}
	if !s.rights(p, false).Update {
		return nil, errNoMajToken
	}
	return p.Client, nil
}

// majVM : une ligne du bloc « Mises à jour des VM ».
type majVM struct {
	VMID    int             `json:"vmid"`
	Name    string          `json:"nom"`
	Status  string          `json:"etat"`
	Info    *pve.UpdateInfo `json:"info,omitempty"`
	Checked string          `json:"verifie_le,omitempty"`
	Busy    bool            `json:"occupee"`
}

// updatesList : GET /api/maj?srv=… — VM du pool, avec le dernier état connu de leurs mises à jour.
func (s *Server) updatesList(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := s.find(r.URL.Query().Get("srv"))
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	cfg := p.Client.Config()
	configured := s.rights(p, false).Update
	out := map[string]interface{}{"configure": configured, "pool": cfg.Pool, "vms": []majVM{}}
	if !configured {
		writeJSON(w, out)
		return
	}
	guests, err := p.Client.Guests()
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	p.Client.LiveStatus(guests, 4*time.Second)
	busy, creating := s.Jobs.Busy(p.ID), s.Jobs.creating(p.ID)
	vms := []majVM{}
	for _, g := range guests {
		if !cfg.Manages(g) || !p.Client.OnNode(g) || isPfSense(cfg, g.VMID) || creating[g.VMID] {
			continue
		}
		v := majVM{VMID: g.VMID, Name: g.Name, Status: g.Status, Busy: busy[g.VMID]}
		if i, ok := s.majs().get(p.ID, g.VMID); ok {
			i := i
			v.Info, v.Checked = &i, i.Checked.Format("02/01 à 15:04")
		}
		vms = append(vms, v)
	}
	sort.Slice(vms, func(a, b int) bool { return vms[a].VMID < vms[b].VMID })
	out["vms"], out["travaux"] = vms, s.Jobs.Snapshot(p.ID)
	writeJSON(w, out)
}

// runSteps : comme Jobs.Run, mais l'étape affichée et le message final sont donnés au fil du travail.
func (j *Jobs) runSteps(srv, account, action, name string, vmid int, fn func(step func(string)) (string, error)) (*Job, error) {
	job, err := j.start(srv, account, action, name, vmid)
	if err != nil {
		return nil, err
	}
	reply := j.copyOf(job) // copie pour la réponse : le travail change ensuite en arrière-plan
	go func() {
		msg, err := fn(func(st string) { j.update(job, func(x *Job) { x.Step = st }) })
		j.finish(job, err, msg)
	}()
	return reply, nil
}

// updatesAction : POST /api/maj/action — {srv, vmid, action: verifier|mettre-a-jour|redemarrer, instantane, allumer}.
func (s *Server) updatesAction(w http.ResponseWriter, r *http.Request, account string) {
	var f struct {
		Server   string `json:"srv"`
		VMID     int    `json:"vmid"`
		Action   string `json:"action"`
		Snapshot bool   `json:"instantane"`
		PowerOn  bool   `json:"allumer"`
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
	mc, err := s.majClient(p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	main := p.Client
	status, err := main.Status(f.VMID) // garde-fou : VM du pool ET de la plage réservée, sinon refus
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	g, _ := main.Guest(f.VMID)
	if f.Action != "redemarrer" { // option absente : rien ne peut marcher, inutile d'allumer la VM ou d'attendre 10 minutes
		if st, err := main.AgentState(f.VMID); err == nil && !st.Option && !(st.Pending && status != "running") {
			writeErr(w, http.StatusBadRequest, pve.ErrAgentOption.Error())
			return
		}
	}
	cache := s.majs()
	var job *Job
	switch f.Action {
	case "verifier":
		if status != "running" && !f.PowerOn {
			writeErr(w, http.StatusBadRequest, "VM éteinte : cochez « l'allumer » pour la vérifier")
			return
		}
		job, err = s.Jobs.runSteps(p.ID, account, "verifier", g.Name, f.VMID, func(step func(string)) (string, error) {
			started := false
			if status != "running" { // allumée le temps de la vérification, puis rééteinte
				step("démarrage de la VM")
				if err := main.Start(f.VMID); err != nil {
					return "", err
				}
				started = true
				step("attente de l'agent invité")
				if err := s.waitAgent(mc, f.VMID); err != nil {
					return "", err
				}
			}
			step("recherche des mises à jour")
			info, err := mc.CheckUpdates(f.VMID)
			if started {
				step("arrêt de la VM (rallumée pour la vérification)")
				if e := main.Stop(f.VMID); err == nil {
					err = e
				}
			}
			if err != nil {
				return "", err
			}
			cache.set(p.ID, info)
			msg := describe(info, "à jour")
			if started {
				msg += " ; VM rééteinte"
			}
			return msg, nil
		})
	case "mettre-a-jour":
		if status != "running" && !f.PowerOn {
			writeErr(w, http.StatusBadRequest, "VM éteinte : cochez « l'allumer le temps de la mise à jour »")
			return
		}
		job, err = s.Jobs.runSteps(p.ID, account, "mettre-a-jour", g.Name, f.VMID, func(step func(string)) (string, error) {
			started := false
			if status != "running" {
				step("démarrage de la VM")
				if err := main.Start(f.VMID); err != nil {
					return "", err
				}
				started = true
				step("attente de l'agent invité")
				if err := s.waitAgent(mc, f.VMID); err != nil {
					return "", err
				}
			}
			snap := ""
			if f.Snapshot {
				snap = pve.SnapshotName(time.Now())
			}
			info, err := mc.Upgrade(f.VMID, snap, step)
			if started { // rééteinte même en cas d'échec : elle était éteinte avant
				step("arrêt de la VM (rallumée pour la mise à jour)")
				if e := main.Stop(f.VMID); err == nil {
					err = e
				}
				info.Reboot = false // éteinte : le nouveau noyau sera pris au prochain démarrage
			}
			if info.Checked.IsZero() {
				info.Checked = time.Now()
			}
			if err != nil {
				if info.Log != "" {
					old, _ := cache.get(p.ID, f.VMID)
					old.Log, old.VMID = info.Log, f.VMID
					cache.set(p.ID, old)
				}
				return "", err
			}
			cache.set(p.ID, info)
			msg := "mise à jour terminée"
			if snap != "" {
				msg += " (instantané " + snap + " conservé)"
			}
			if info.Reboot {
				msg += " ; redémarrage nécessaire"
			}
			if started {
				msg += " ; VM rééteinte"
			}
			return msg, nil
		})
	case "redemarrer":
		if status != "running" {
			writeErr(w, http.StatusBadRequest, "la VM est éteinte : il suffira de la démarrer")
			return
		}
		job, err = s.Jobs.runSteps(p.ID, account, "redemarrer", g.Name, f.VMID, func(step func(string)) (string, error) {
			step("arrêt (60 s au plus, puis forcé)")
			if err := main.Stop(f.VMID); err != nil {
				return "", err
			}
			step("démarrage")
			if err := main.Start(f.VMID); err != nil {
				return "", err
			}
			if i, ok := cache.get(p.ID, f.VMID); ok {
				i.Reboot = false
				cache.set(p.ID, i)
			}
			return "VM redémarrée", nil
		})
	default:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("action inconnue : %q", f.Action))
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, job)
}

// waitAgent : attend que l'agent invité réponde après un démarrage.
func (s *Server) waitAgent(c *pve.Client, vmid int) error {
	end := time.Now().Add(s.Jobs.AgentWait)
	for {
		// deux réponses de suite : juste après le démarrage, l'agent répond une fois puis peut rester muet un moment
		if c.AgentPing(vmid) == nil {
			time.Sleep(s.Jobs.Poll)
			if c.AgentPing(vmid) == nil {
				return nil
			}
		}
		if time.Now().After(end) {
			return fmt.Errorf("l'agent invité ne répond pas après %s : qemu-guest-agent est-il installé dans la VM ?", s.Jobs.AgentWait)
		}
		time.Sleep(s.Jobs.Poll)
	}
}

func describe(i pve.UpdateInfo, none string) string {
	if i.NoApt {
		return "ni apt ni dnf dans cette VM (pfSense, Windows…) : non prise en charge"
	}
	msg := none
	if i.Warning != "" && len(i.Packages) == 0 { // dépôts injoignables : rien ne dit qu'elle est à jour
		msg = "vérification impossible : dépôts injoignables (VM sans accès Internet ?)"
	}
	if n := len(i.Packages); n > 0 {
		msg = fmt.Sprintf("%d mise(s) à jour en attente", n)
	}
	if i.Reboot {
		msg += " ; redémarrage nécessaire"
	}
	return msg
}
