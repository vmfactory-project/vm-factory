package serveur

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"vmfactory/launcher/internal/pve"
)

// Réseaux internes d'un serveur : chaque réseau du plan (lan_server, lan_client, lan_dmz) est relié à un pont ou un
// VNet déjà créé dans Proxmox, choisi dans la page. VM Factory ne crée ni ne modifie aucun réseau de Proxmox.

// netRow : un réseau interne tel que l'affiche la page.
type netRow struct {
	Name    string `json:"nom"`
	Bridge  string `json:"pont"` // vide : réseau non utilisé sur ce serveur
	CIDR    string `json:"cidr"`
	Gateway string `json:"passerelle"`
}

// internalNets : les réseaux du plan, reliés ou non, avec leur adressage.
func internalNets(cfg pve.Config) []netRow {
	out := []netRow{}
	for _, n := range pve.PlanNets {
		sn := cfg.Subnet(n)
		out = append(out, netRow{Name: n, Bridge: cfg.Bridges[n], CIDR: sn.CIDR, Gateway: sn.Gateway})
	}
	return out
}

// bridgesList : POST /api/serveurs/ponts — ponts et VNets que ce jeton peut utiliser sur le nœud du serveur.
func (s *Server) bridgesList(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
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
	list, err := p.Client.NodeBridges()
	if err != nil {
		// Liste illisible (droits) : la page laisse alors taper le nom du pont
		writeJSON(w, map[string]interface{}{"ponts": []pve.BridgeInfo{}, "erreur": err.Error(), "wan": p.Client.Config().WANBridge})
		return
	}
	writeJSON(w, map[string]interface{}{"ponts": list, "wan": p.Client.Config().WANBridge})
}

// networksSet : POST /api/serveurs/reseaux — relie les réseaux du plan à des ponts et règle leur adressage.
func (s *Server) networksSet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string   `json:"srv"`
		Nets   []netRow `json:"reseaux"`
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
	bridges, addressing := map[string]string{}, map[string]string{}
	for k, v := range cfg.Bridges { // réseaux hors plan éventuellement écrits à la main : gardés
		if !isPlanNet(k) {
			bridges[k] = v
		}
	}
	usedBr := map[string]string{}
	var prefixes []netip.Prefix
	var names []string
	for _, n := range f.Nets {
		if !isPlanNet(n.Name) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("réseau inconnu « %s »", n.Name))
			return
		}
		n.Bridge, n.CIDR, n.Gateway = strings.TrimSpace(n.Bridge), strings.TrimSpace(n.CIDR), strings.TrimSpace(n.Gateway)
		if n.CIDR == "" && n.Gateway == "" {
			d := pve.DefaultSubnets[n.Name]
			n.CIDR, n.Gateway = d.CIDR, d.Gateway
		}
		if err := pve.CheckSubnet(n.CIDR, n.Gateway); err != nil {
			writeErr(w, http.StatusBadRequest, n.Name+" : "+err.Error())
			return
		}
		pfx := netip.MustParsePrefix(n.CIDR)
		for i, o := range prefixes {
			if o.Overlaps(pfx) {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s et %s : les deux réseaux se chevauchent (%s, %s)", names[i], n.Name, o, pfx))
				return
			}
		}
		prefixes, names = append(prefixes, pfx), append(names, n.Name)
		if d := pve.DefaultSubnets[n.Name]; n.CIDR != d.CIDR || n.Gateway != d.Gateway {
			addressing[n.Name] = n.CIDR + " " + n.Gateway
		}
		if n.Bridge == "" {
			continue
		}
		switch {
		case !pve.ValidBridgeName(n.Bridge):
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s : nom de pont invalide « %s »", n.Name, n.Bridge))
			return
		case n.Bridge == cfg.WANBridge:
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s : %s est le réseau de la box (WAN) ; un réseau interne doit être un autre pont, isolé", n.Name, n.Bridge))
			return
		case usedBr[n.Bridge] != "":
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s et %s : le même pont (%s) ne peut pas servir à deux réseaux", usedBr[n.Bridge], n.Name, n.Bridge))
			return
		}
		usedBr[n.Bridge] = n.Name
		bridges[n.Name] = n.Bridge
	}
	cfg.Bridges, cfg.Addressing = bridges, addressing
	if _, err := s.storeConfig(p.ID, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func isPlanNet(n string) bool {
	for _, x := range pve.PlanNets {
		if x == n {
			return true
		}
	}
	return false
}
