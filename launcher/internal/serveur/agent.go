package serveur

import (
	"errors"
	"net/http"
	"strconv"
	"time"
)

// agentInstallWait : attente de l'agent invité après son activation (démarrage d'une VM, bureau compris).
var agentInstallWait = 4 * time.Minute

// guestAgent : /api/vm/agent
//
//	GET  ?srv=&vmid=   état de l'agent invité d'une VM (option de Proxmox, réponse dans la VM)
//	POST {srv, vmid}   active l'option, redémarre la VM si elle est allumée, puis vérifie que l'agent répond. Le programme
//	                   qemu-guest-agent doit déjà être installé dans la VM (la page donne la commande).
func (s *Server) guestAgent(w http.ResponseWriter, r *http.Request, account string) {
	var f struct {
		Server string `json:"srv"`
		VMID   int    `json:"vmid"`
	}
	if r.Method == http.MethodGet {
		f.Server = r.URL.Query().Get("srv")
		f.VMID, _ = strconv.Atoi(r.URL.Query().Get("vmid"))
	} else if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(f.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	c := p.Client
	st, err := c.AgentState(f.VMID) // garde-fou : VM de VM Factory ou adoptée, sinon refus
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, st)
		return
	}
	if s.refuseReadOnly(w, p) {
		return
	}
	g, err := c.Guest(f.VMID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	job, err := s.Jobs.runSteps(p.ID, account, "agent", g.Name, f.VMID, func(step func(string)) (string, error) {
		step("activation de l'option « Agent QEMU » dans Proxmox")
		if err := c.EnableAgent(f.VMID); err != nil {
			return "", err
		}
		if !st.Running {
			return "option activée : elle sera prise en compte au prochain démarrage de la VM", nil
		}
		if !st.Option { // réglage pris en compte seulement après un arrêt complet
			step("arrêt de la VM (60 s au plus), rien à faire dans la VM")
			if err := c.Stop(f.VMID); err != nil {
				return "", err
			}
			step("démarrage")
			if err := c.Start(f.VMID); err != nil {
				return "", err
			}
		}
		step("attente de l'agent invité")
		for end := time.Now().Add(agentInstallWait); time.Now().Before(end); time.Sleep(s.Jobs.Poll) {
			if c.AgentPing(f.VMID) == nil {
				dropIPs(p.ID, f.VMID)
				return "agent invité en place", nil
			}
		}
		return "", errors.New("option activée, mais l'agent invité ne répond pas : vérifiez que qemu-guest-agent est installé et démarré dans la VM. " +
			"Tant qu'il ne répond pas, un arrêt depuis Proxmox ou VM Factory finit par être forcé")
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, job)
}
