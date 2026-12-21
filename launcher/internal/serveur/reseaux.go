package serveur

import (
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strings"

	"vmfactory/launcher/internal/pve"
)

// Réseaux internes d'un serveur : les ponts (ou VNets) où les pfSense de VM Factory branchent leurs cartes LAN.
// VM Factory ne crée ni ne modifie aucun réseau de Proxmox ; il retient seulement un nom lisible par pont.

// routerOn : un pfSense présent sur un réseau.
type routerOn struct {
	VMID  int    `json:"vmid"`
	Name  string `json:"nom"`
	IP    string `json:"ip"`
	DHCP  string `json:"dhcp,omitempty"`
	Relay string `json:"relais,omitempty"` // relais DHCP vers ce serveur
}

// netRow : un réseau interne tel que l'affiche la page (un pont, son adressage, les pfSense qui y sont).
type netRow struct {
	Bridge  string     `json:"pont"`
	Label   string     `json:"nom,omitempty"` // nom donné dans la page (vide = le nom du pont)
	CIDR    string     `json:"cidr,omitempty"`
	Routers []routerOn `json:"pfsense"`
}

// livePfSenses : pfSense de VM Factory encore présents dans le pool (ceux supprimés entre-temps sont ignorés).
func livePfSenses(cfg pve.Config, guests []pve.Guest) map[int]pve.Guest {
	out := map[int]pve.Guest{}
	for _, g := range guests {
		if _, ok := cfg.PfSenses[g.VMID]; ok && g.Pool == cfg.Pool && g.Template != 1 {
			out[g.VMID] = g
		}
	}
	return out
}

// internalNets : réseaux utilisés par les pfSense, puis ponts seulement nommés, triés par pont.
func internalNets(cfg pve.Config, guests []pve.Guest) []netRow {
	live := livePfSenses(cfg, guests)
	rows := map[string]*netRow{}
	get := func(b string) *netRow {
		if rows[b] == nil {
			rows[b] = &netRow{Bridge: b, Label: cfg.BridgeNames[b], Routers: []routerOn{}}
		}
		return rows[b]
	}
	ids := make([]int, 0, len(live))
	for id := range live {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		for _, f := range cfg.PfSenses[id].Ifaces {
			r := get(f.Bridge)
			r.CIDR = f.CIDR
			r.Routers = append(r.Routers, routerOn{VMID: id, Name: live[id].Name, IP: f.IP, DHCP: f.DHCP, Relay: f.Relay})
		}
	}
	for b := range cfg.BridgeNames {
		get(b)
	}
	out := make([]netRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bridge < out[j].Bridge })
	return out
}

// netOf : le réseau interne d'un pont (adressage et pfSense), s'il a au moins un pfSense.
func netOf(cfg pve.Config, guests []pve.Guest, bridge string) (netRow, bool) {
	for _, r := range internalNets(cfg, guests) {
		if r.Bridge == bridge && len(r.Routers) > 0 {
			return r, true
		}
	}
	return netRow{}, false
}

// pfTab : un onglet du cadre « Pare-feu pfSense ».
type pfTab struct {
	VMID   int           `json:"vmid"`
	Name   string        `json:"nom"`
	Status string        `json:"etat"`
	WAN    string        `json:"pont_wan"`
	WANIP  string        `json:"wan,omitempty"`
	Ifaces []pve.PfIface `json:"cartes"`
	Shared []string      `json:"partages,omitempty"` // ponts partagés avec un autre pfSense
}

// pfSenseTabs : les pfSense de VM Factory du serveur, par numéro.
func pfSenseTabs(cfg pve.Config, guests []pve.Guest, ips map[int][]string) []pfTab {
	live := livePfSenses(cfg, guests)
	count := map[string]int{}
	for id := range live {
		for _, f := range cfg.PfSenses[id].Ifaces {
			count[f.Bridge]++
		}
	}
	out := []pfTab{}
	for id, g := range live {
		p := cfg.PfSenses[id]
		t := pfTab{VMID: id, Name: g.Name, Status: g.Status, WAN: p.WAN, Ifaces: p.Ifaces}
		for _, f := range p.Ifaces {
			if count[f.Bridge] > 1 {
				t.Shared = append(t.Shared, f.Bridge)
			}
		}
		for _, ip := range ips[id] {
			if !ifaceIP(p, ip) {
				t.WANIP = ip
			}
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].VMID < out[j].VMID })
	return out
}

func ifaceIP(p pve.PfSense, ip string) bool {
	for _, f := range p.Ifaces {
		if f.IP == ip {
			return true
		}
	}
	return false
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

// networksSet : POST /api/serveurs/reseaux — nom lisible d'un pont (vide : nom retiré).
func (s *Server) networksSet(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
		Bridge string `json:"pont"`
		Label  string `json:"nom"`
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
	f.Bridge, f.Label = strings.TrimSpace(f.Bridge), strings.TrimSpace(f.Label)
	if !pve.ValidBridgeName(f.Bridge) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("nom de pont invalide « %s »", f.Bridge))
		return
	}
	if len([]rune(f.Label)) > 30 || strings.ContainsAny(f.Label, "\"\\\r\n") {
		writeErr(w, http.StatusBadRequest, "nom trop long (30 caractères au plus) ou avec un guillemet")
		return
	}
	cfg := p.Client.Config()
	names := map[string]string{}
	for k, v := range cfg.BridgeNames {
		names[k] = v
	}
	if f.Label == "" {
		delete(names, f.Bridge)
	} else {
		names[f.Bridge] = f.Label
	}
	cfg.BridgeNames = names
	if _, err := s.storeConfig(p.ID, cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// inCIDR : l'adresse est-elle dans le réseau ?
func inCIDR(ip, cidr string) bool {
	a, err := netip.ParseAddr(ip)
	p, err2 := netip.ParsePrefix(cidr)
	return err == nil && err2 == nil && p.Contains(a)
}
