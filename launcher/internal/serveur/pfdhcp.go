package serveur

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"vmfactory/launcher/internal/isogen"
	"vmfactory/launcher/internal/plan"
	"vmfactory/launcher/internal/pve"
)

// Serveur DHCP et relais DHCP d'un pfSense déjà créé, carte par carte. La modification est un script PHP que
// l'agent labinit.sh de pfSense exécute une seule fois (fonctions de pfSense : le reste de la configuration, y
// compris les réglages faits à la main, n'est pas touché). Elle arrive par un CD (jeton qui peut envoyer des ISO ;
// pfSense le lit toutes les 20 s, ou à son démarrage s'il est éteint) ou par l'agent invité (fichiers
// incoming.patch.* : agent labinit.sh de la 2i.9 ou plus récent, pfSense allumé). Le résultat est lu dans
// /var/log/labinit.log (« Modification <id> » puis « OK : … » ou « ECHEC … »).

// pfPatchWait : attente de la réponse de pfSense.
var pfPatchWait = 2 * time.Minute

// pfLog : journal de labinit.sh dans pfSense.
const pfLog = "/var/log/labinit.log"

// pfDHCPSet : POST /api/serveurs/pfsense-dhcp {srv, vmid, cartes: [{dhcp, relais}, …]} (une entrée par carte LAN).
func (s *Server) pfDHCPSet(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Server string `json:"srv"`
		VMID   int    `json:"vmid"`
		Ifaces []struct {
			DHCP  string `json:"dhcp"`
			Relay string `json:"relais"`
		} `json:"cartes"`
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
	cfg := p.Client.Config()
	old, ok := cfg.PfSenses[req.VMID]
	if !ok {
		writeErr(w, http.StatusNotFound, "ce pfSense n'a pas été créé par VM Factory sur ce serveur")
		return
	}
	if len(req.Ifaces) != len(old.Ifaces) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("%d cartes attendues", len(old.Ifaces)))
		return
	}
	pf := pve.PfSense{WAN: old.WAN, Ifaces: append([]pve.PfIface(nil), old.Ifaces...)}
	for i, f := range req.Ifaces {
		pf.Ifaces[i].DHCP, pf.Ifaces[i].Relay = strings.ReplaceAll(f.DHCP, " ", ""), strings.TrimSpace(f.Relay)
	}
	rt := s.rights(p, false)
	if !rt.ISOUpload && !rt.AgentWrite {
		writeErr(w, http.StatusForbidden, "le jeton ne peut ni envoyer de CD ni écrire par l'agent invité : réglez le DHCP dans l'interface web de pfSense")
		return
	}
	id := p.ID
	job, err := s.Jobs.PfDHCP(p, account, req.VMID, pf, rt.ISOUpload, func(done pve.PfSense) {
		if q, ok := s.find(id); ok {
			c := q.Client.Config()
			if _, still := c.PfSenses[req.VMID]; still {
				c.PfSenses[req.VMID] = done
				_, _ = s.storeConfig(id, c)
			}
		}
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, job)
}

// PfDHCP : contrôles, puis modification du serveur et du relais DHCP de pfSense en arrière-plan ; done reçoit les
// réglages à noter une fois la modification appliquée (ou en attente du démarrage de pfSense).
func (j *Jobs) PfDHCP(p Proxmox, account string, vmid int, pf pve.PfSense, viaCD bool, done func(pve.PfSense)) (*Job, error) {
	c := p.Client
	if _, err := c.Status(vmid); err != nil { // garde-fou : VM du pool et de la plage
		return nil, err
	}
	g, err := c.Guest(vmid)
	if err != nil {
		return nil, err
	}
	guests, err := c.Guests()
	if err != nil {
		return nil, err
	}
	subnets, ifs, err := checkPf(c.Config(), guests, pf.WAN, pf.Ifaces, vmid)
	if err != nil {
		return nil, err
	}
	pf.Ifaces = ifs
	php, err := plan.DHCPRelayPatch(subnets)
	if err != nil {
		return nil, err
	}
	job, err := j.start(p.ID, account, "pfsense-dhcp", g.Name, vmid)
	if err != nil {
		return nil, err
	}
	reply := j.copyOf(job)
	go func() {
		msg, err := j.pfPatch(c, job, vmid, "serveur et relais DHCP", php, viaCD)
		if err == nil && done != nil {
			done(pf)
		}
		j.finish(job, err, msg)
	}()
	return reply, nil
}

// pfPatchISO : nom du CD de modification d'un pfSense (remplacé à chaque modification).
func pfPatchISO(vmid int) string { return fmt.Sprintf("vmf-%d-patch.iso", vmid) }

// pfPatch envoie une modification à pfSense et attend son résultat.
func (j *Jobs) pfPatch(c *pve.Client, job *Job, vmid int, desc string, php []byte, viaCD bool) (string, error) {
	step := func(s string) { j.update(job, func(x *Job) { x.Step = s }) }
	id := time.Now().UTC().Format("20060102T150405.000")
	env := []byte(fmt.Sprintf("VMF_PATCH_ID='%s'\nVMF_PATCH_DESC='%s'\n", id, strings.ReplaceAll(desc, "'", "")))
	running := c.CurrentStatus(vmid) == "running"
	iso := pfPatchISO(vmid)
	if viaCD {
		step("envoi de la modification (CD)")
		if c.InDrive(vmid, iso) { // modification précédente restée dans le lecteur : même nom, donc retirée d'abord
			if err := emptyCD(c, vmid); err != nil {
				return "", err
			}
		}
		_ = c.DeleteISO(iso) // CD d'une modification précédente
		data := isogen.BuildSized("LABCFG", []isogen.File{{Name: "patch.env", Data: env}, {Name: "patch.php", Data: php}}, pfCDSize)
		if err := c.UploadISO(iso, data); err != nil {
			return "", err
		}
		if err := c.SetConfig(vmid, url.Values{"ide2": {c.ISOVolume(iso) + ",media=cdrom"}}); err != nil {
			_ = c.DeleteISO(iso)
			return "", err
		}
		if !running {
			return "pfSense est éteint : la modification sera appliquée à son prochain démarrage", nil
		}
	} else {
		if !running {
			return "", errors.New("pfSense est éteint : démarrez-le, puis recommencez (la modification passe par son agent invité)")
		}
		step("dépôt de la modification par l'agent invité")
		if err := c.AgentWriteFile(vmid, PfStateDir+"/incoming.patch.php", php); err != nil {
			return "", fmt.Errorf("dépôt de la modification : %w", err)
		}
		if err := c.AgentWriteFile(vmid, PfStateDir+"/incoming.patch.env", env); err != nil {
			return "", fmt.Errorf("dépôt de la modification : %w", err)
		}
	}
	step("application par pfSense (une minute au plus)")
	end := time.Now().Add(pfPatchWait)
	for {
		if log, err := c.AgentReadFile(vmid, pfLog); err == nil {
			if ok, msg, found := patchResult(log, id); found {
				if viaCD { // CD de modification retiré (l'identifiant est noté, mais autant ne rien laisser), CD vide remis
					if emptyCD(c, vmid) == nil {
						_ = c.DeleteISO(iso)
					}
				}
				if !ok {
					return "", fmt.Errorf("pfSense a refusé la modification : %s", msg)
				}
				return "pfSense : " + msg, nil
			}
		}
		if time.Now().After(end) {
			if viaCD {
				return "", fmt.Errorf("pas de réponse de pfSense en %d minutes : le CD reste dans son lecteur, la modification sera appliquée à son prochain démarrage", int(pfPatchWait.Minutes()))
			}
			return "", fmt.Errorf("pas de réponse de pfSense en %d minutes : son modèle a sans doute été préparé avant la 2i.9 (agent sans modification par l'agent invité). Refaites le modèle pfSense avec le tutoriel, ou réglez le DHCP dans l'interface web de pfSense", int(pfPatchWait.Minutes()))
		}
		if e := interrupted(c, vmid); e != nil {
			return "", e
		}
		time.Sleep(j.Poll)
	}
}

// patchResult : résultat de la modification id dans le journal de labinit.sh (found = false : pas encore appliquée).
func patchResult(log, id string) (ok bool, msg string, found bool) {
	i := strings.LastIndex(log, "Modification "+id)
	if i < 0 {
		return false, "", false
	}
	lines := strings.Split(log[i:], "\n")
	for _, l := range lines[1:] {
		l = strings.TrimSpace(l)
		if strings.HasSuffix(l, " OK :") { // PHP n'a rien écrit : script illisible (CD mal lu), rien n'a été modifié
			return false, "le script de modification n'a pas pu être lu dans pfSense (rien n'a été modifié) : recommencez", true
		}
		// lignes du journal : « AAAA-MM-JJ HH:MM:SS   OK : … » ou « …   ECHEC (n) : … »
		if k := strings.Index(l, "OK : "); k >= 0 && !strings.Contains(l[:k], "ECHEC") {
			return true, strings.TrimSpace(l[k+5:]), true
		}
		if k := strings.Index(l, "ECHEC"); k >= 0 {
			m := l[k:]
			if c := strings.Index(m, " : "); c >= 0 {
				m = m[c+3:]
			}
			return false, strings.TrimSpace(m), true
		}
	}
	return false, "", false
}
