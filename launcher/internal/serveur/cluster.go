package serveur

// Nœuds d'un cluster Proxmox et serveurs en lecture seule (étape 2f.8).
//
// Dans un cluster, les comptes Proxmox, leurs jetons et leurs droits sont communs à tous les nœuds. Avec un seul
// compte vmfactory@pve, ajouter un deuxième nœud recréait le jeton (le premier serveur ne se connectait plus) et
// ses droits s'appliquaient aux deux nœuds. Désormais, chaque nœud d'un cluster a SON compte
// (vmfactory-<nœud>@pve, voir pve.AccountFor), avec son jeton et ses propres droits : chaque serveur de la page
// s'administre à part. Un Proxmox seul garde vmfactory@pve.
//
// La « lecture seule » est en plus appliquée par VM Factory lui-même, serveur par serveur
// (POST /api/serveurs/lecture-seule) : les fonctions qui écrivent sont refusées ici, et le client Proxmox de ce
// serveur n'envoie plus que des lectures (pve.ErrReadOnly).

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	"vmfactory/launcher/internal/pve"
)

// sibling : un serveur déjà dans la page qui utilise ce même jeton (identifiant tokenID) et qu'accepte ce
// Proxmox (même nœud déclaré sous une autre adresse, par exemple). Son jeton est réutilisé au lieu d'être recréé :
// le recréer couperait ce serveur.
func (s *Server) sibling(url, fp, tokenID string) (Proxmox, bool) {
	for _, p := range s.list() {
		c := p.Client.Config()
		if c.TokenID == tokenID && c.TokenSecret != "" && pve.TokenWorks(url, fp, tokenID, c.TokenSecret) {
			return p, true
		}
	}
	return Proxmox{}, false
}

// storeConfig réécrit le fichier d'un serveur et remplace son client (droits relus au prochain appel).
func (s *Server) storeConfig(id string, cfg pve.Config) (Proxmox, error) {
	if s.DataDir != "" {
		if err := pve.WriteConfig(filepath.Join(s.DataDir, "serveurs", id+".toml"), cfg); err != nil {
			return Proxmox{}, err
		}
	}
	c := pve.New(cfg)
	s.replace(id, c)
	s.forgetRights(id)
	return Proxmox{ID: id, Client: c}, nil
}

// refuseReadOnly répond 403 et renvoie true si le serveur est en lecture seule.
func (s *Server) refuseReadOnly(w http.ResponseWriter, p Proxmox) bool {
	cfg := p.Client.Config()
	if !cfg.ReadOnly {
		return false
	}
	writeErr(w, http.StatusForbidden, "« "+cfg.Name+" » est en lecture seule : VM Factory n'y crée ni ne modifie aucune VM. "+
		"Pour changer : menu des serveurs (en haut à gauche), « Lecture seule ».")
	return true
}

// readOnlySet : POST /api/serveurs/lecture-seule {srv, actif} — active ou retire la lecture seule d'un serveur.
func (s *Server) readOnlySet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
		On     bool   `json:"actif"`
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
	if f.On && len(s.Jobs.Busy(p.ID)) > 0 {
		writeErr(w, http.StatusConflict, "une opération est en cours sur ce serveur : attendez la fin avant de le passer en lecture seule")
		return
	}
	cfg := p.Client.Config()
	cfg.ReadOnly = f.On
	p, err := s.storeConfig(p.ID, cfg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, s.rights(p, false))
}

// rangeSet : POST /api/serveurs/plage {srv, min, max} — change la plage de numéros de VM Factory sur ce serveur.
// Les VM du pool qui entrent dans la plage passent sous le contrôle de VM Factory (démarrer, supprimer…) ; celles qui
// en sortent ne sont plus que présentées. Rien n'est modifié sur Proxmox : seul le fichier du serveur change.
func (s *Server) rangeSet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
		Min    int    `json:"min"`
		Max    int    `json:"max"`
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
	if f.Min < 100 || f.Max < f.Min || f.Max > 999999999 {
		writeErr(w, http.StatusBadRequest, "plage invalide : un début d'au moins 100 et une fin au moins égale au début (ex. 8000 à 8999)")
		return
	}
	if len(s.Jobs.Busy(p.ID)) > 0 {
		writeErr(w, http.StatusConflict, "une opération est en cours sur ce serveur : attendez la fin avant de changer la plage")
		return
	}
	cfg := p.Client.Config()
	cfg.VMIDMin, cfg.VMIDMax = f.Min, f.Max
	if _, err := s.storeConfig(p.ID, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// adoptSet : POST /api/serveurs/adopter {srv, vmid, adopter} — confie (ou rend) une VM du pool hors de la plage à
// VM Factory. Seul le fichier du serveur change ; la VM doit être dans le pool de ce serveur.
func (s *Server) adoptSet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
		VMID   int    `json:"vmid"`
		On     bool   `json:"adopter"`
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
	cfg := p.Client.Config()
	outPool := false
	if f.On {
		g, err := p.Client.Guest(f.VMID)
		if err != nil || g.Template == 1 || g.Type == "lxc" || !p.Client.OnNode(g) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%d n'est pas une VM de ce nœud : impossible de l'adopter", f.VMID))
			return
		}
		if g.Pool != cfg.Pool {
			if cfg.ReadOnly || !s.rights(p, false).AllVMs {
				writeErr(w, http.StatusForbidden, "adopter une VM hors du pool "+cfg.Pool+" demande le niveau « Gestion de toutes les VM du Proxmox » (bouton « Droits »)")
				return
			}
			outPool = true
		}
	}
	keep := []int{}
	for _, id := range cfg.Adopted {
		if id != f.VMID {
			keep = append(keep, id)
		}
	}
	if f.On && (outPool || !cfg.InScope(f.VMID)) {
		keep = append(keep, f.VMID)
	}
	cfg.Adopted = keep
	dropIPs(p.ID, f.VMID)                     // adresse et état de l'agent invité relus tout de suite
	cfg.DeleteOK = onlyIn(cfg.DeleteOK, keep) // VM rendue : sa suppression est de nouveau bloquée
	if _, err := s.storeConfig(p.ID, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// deleteSet : POST /api/serveurs/suppression — active (ou bloque de nouveau) la suppression d'UNE VM adoptée hors du pool.
func (s *Server) deleteSet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
		VMID   int    `json:"vmid"`
		On     bool   `json:"activer"`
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
	cfg := p.Client.Config()
	g, err := p.Client.Guest(f.VMID)
	if err != nil || g.Pool == cfg.Pool || !cfg.HasAdopted(f.VMID) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("la VM %d n'est pas une VM adoptée hors du pool %s", f.VMID, cfg.Pool))
		return
	}
	if f.On && (cfg.ReadOnly || !s.rights(p, false).AllVMs) {
		writeErr(w, http.StatusForbidden, "supprimer une VM hors du pool "+cfg.Pool+" demande le niveau « Gestion de toutes les VM du Proxmox » (bouton « Droits »)")
		return
	}
	keep := []int{}
	for _, id := range cfg.DeleteOK {
		if id != f.VMID {
			keep = append(keep, id)
		}
	}
	if f.On {
		keep = append(keep, f.VMID)
	}
	cfg.DeleteOK = keep
	if _, err := s.storeConfig(p.ID, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// modelPoolsSet : POST /api/serveurs/pools-modeles — pools supplémentaires où VM Factory cherche des modèles.
// Seuls les modèles y sont lus ; les VM créées restent dans le pool principal.
func (s *Server) modelPoolsSet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string   `json:"srv"`
		Pools  []string `json:"pools"`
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
	cfg := p.Client.Config()
	keep, seen := []string{}, map[string]bool{cfg.Pool: true}
	for _, name := range f.Pools {
		name = strings.TrimSpace(name)
		if seen[name] {
			continue
		}
		if !pve.ValidPoolName(name) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("nom de pool invalide « %s »", name))
			return
		}
		seen[name] = true
		keep = append(keep, name)
	}
	sort.Strings(keep)
	cfg.ModelPools = keep
	if _, err := s.storeConfig(p.ID, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// modelPools : pools de modèles ajoutés (liste jamais nulle, pour le JSON).
func modelPools(c pve.Config) []string {
	if c.ModelPools == nil {
		return []string{}
	}
	return c.ModelPools
}

// sortedKeys : clés d'un ensemble, triées.
func sortedKeys(m map[string]bool) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// consoleSet : POST /api/serveurs/console {srv, url} — adresse de Proxmox ouverte par le bouton « Console » du
// navigateur (vide : la même que celle du serveur). Seulement http(s)://hôte[:port], sans chemin.
func (s *Server) consoleSet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
		URL    string `json:"url"`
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
	u := strings.TrimRight(strings.TrimSpace(f.URL), "/")
	if u != "" {
		if !strings.Contains(u, "://") {
			u = "https://" + u
		}
		u = pve.NormalizeURL(u)
		if pu, err := url.Parse(u); err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" || (pu.Path != "" && pu.Path != "/") || strings.ContainsAny(u, "\"\\ ") {
			writeErr(w, http.StatusBadRequest, "adresse invalide : https://<nom ou adresse du nœud>:8006 (ex. https://192.0.2.10:8006)")
			return
		}
	}
	cfg := p.Client.Config()
	cfg.ConsoleURL = u
	if _, err := s.storeConfig(p.ID, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"url_console": u})
}
