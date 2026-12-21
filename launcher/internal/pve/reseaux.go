package pve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Réseaux internes sur Proxmox : des ponts ou VNets qui EXISTENT déjà (VM Factory n'en crée aucun). Chaque pfSense
// de VM Factory y branche ses cartes LAN, avec pour chacune un réseau (CIDR), son adresse sur ce réseau et, au plus
// un par réseau, un serveur DHCP. Plusieurs pfSense peuvent partager un pont (réseau de transit) : même CIDR,
// adresses différentes. Les VM branchées sur un pont prennent pour passerelle l'un des pfSense qui y sont.

// PfIface : une carte LAN d'un pfSense (em1, em2… dans l'ordre).
type PfIface struct {
	Bridge string `json:"pont"`
	CIDR   string `json:"cidr"`
	IP     string `json:"ip"`               // adresse de pfSense sur ce réseau
	DHCP   string `json:"dhcp,omitempty"`   // plage « début-fin » de son serveur DHCP (vide = aucun)
	Relay  string `json:"relais,omitempty"` // relais DHCP : adresse du serveur DHCP vers lequel relayer (vide = aucun)
}

// PfSense : un pfSense de VM Factory : pont de sa carte WAN (em0) et ses cartes LAN.
type PfSense struct {
	WAN    string    `json:"wan"`
	Ifaces []PfIface `json:"cartes"`
}

// String : forme du fichier de configuration, « wan=vmbr0;em1=et161a|10.10.10.0/24|10.10.10.1|10.10.10.100-10.10.10.199 »
// (un 5e champ, l'adresse du serveur DHCP relayé, seulement s'il y a un relais).
func (p PfSense) String() string {
	parts := []string{"wan=" + p.WAN}
	for i, f := range p.Ifaces {
		x := fmt.Sprintf("em%d=%s|%s|%s|%s", i+1, f.Bridge, f.CIDR, f.IP, f.DHCP)
		if f.Relay != "" {
			x += "|" + f.Relay
		}
		parts = append(parts, x)
	}
	return strings.Join(parts, ";")
}

// ParsePfSense lit la forme écrite par String.
func ParsePfSense(s string) (PfSense, error) {
	var p PfSense
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return p, fmt.Errorf("élément illisible « %s »", part)
		}
		if k == "wan" {
			p.WAN = v
			continue
		}
		f := strings.Split(v, "|")
		if !strings.HasPrefix(k, "em") || (len(f) != 4 && len(f) != 5) {
			return p, fmt.Errorf("carte illisible « %s »", part)
		}
		pi := PfIface{Bridge: f[0], CIDR: f[1], IP: f[2], DHCP: f[3]}
		if len(f) == 5 {
			pi.Relay = f[4]
		}
		p.Ifaces = append(p.Ifaces, pi)
	}
	if p.WAN == "" || len(p.Ifaces) == 0 {
		return p, fmt.Errorf("pont WAN ou cartes LAN absents")
	}
	return p, nil
}

var reBridge = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,31}$`)

// ValidBridgeName : nom de pont ou de VNet Proxmox plausible (vmbr1, et161a, vlan014…).
func ValidBridgeName(b string) bool { return reBridge.MatchString(b) }

// CheckSubnet vérifie l'adressage d'un réseau : IPv4, de /16 à /29, passerelle dans le réseau (ni adresse réseau
// ni diffusion).
func CheckSubnet(cidr, gateway string) error {
	p, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil || !p.Addr().Is4() || p.Bits() < 16 || p.Bits() > 29 {
		return fmt.Errorf("réseau %q invalide : une adresse IPv4 et un masque de /16 à /29 (ex. 10.10.10.0/24)", cidr)
	}
	if p.Masked() != p {
		return fmt.Errorf("réseau %q : écrivez l'adresse du réseau (%s)", cidr, p.Masked())
	}
	gw, err := netip.ParseAddr(strings.TrimSpace(gateway))
	if err != nil || !p.Contains(gw) {
		return fmt.Errorf("passerelle %q hors du réseau %s", gateway, p)
	}
	last := p.Addr().As4()
	n := 32 - p.Bits()
	v := uint32(last[0])<<24 | uint32(last[1])<<16 | uint32(last[2])<<8 | uint32(last[3]) | (1<<n - 1)
	if gw == p.Addr() || gw == netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}) {
		return fmt.Errorf("passerelle %s : c'est l'adresse du réseau ou de diffusion", gw)
	}
	return nil
}

// BridgeInfo : un pont ou un VNet du nœud, tel que le propose l'assistant « Créer VM » de Proxmox.
type BridgeInfo struct {
	Name    string `json:"nom"`
	Comment string `json:"commentaire,omitempty"`
}

// NodeBridges : ponts et VNets utilisables sur le nœud du serveur. Proxmox ne renvoie à un compte limité que ceux
// qu'il peut utiliser (droit SDN.Use), comme dans son propre assistant.
func (c *Client) NodeBridges() ([]BridgeInfo, error) {
	data, err := c.call(http.MethodGet, "/nodes/"+c.cfg.Node+"/network", url.Values{"type": {"any_bridge"}})
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Iface    string `json:"iface"`
		Comments string `json:"comments"`
		Alias    string `json:"alias"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("liste des ponts illisible : %w", err)
	}
	out := []BridgeInfo{}
	for _, b := range raw {
		com := strings.TrimSpace(b.Comments)
		if com == "" {
			com = strings.TrimSpace(b.Alias)
		}
		out = append(out, BridgeInfo{Name: b.Iface, Comment: com})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// NoteIP : ligne de la note (description) d'une VM créée sur un réseau interne, pour retrouver son adresse fixe
// lors des créations suivantes (même VM éteinte) : « vmf-ip: lan_server 10.10.10.10 ».
func NoteIP(net, ip string) string { return "vmf-ip: " + net + " " + ip }

// NotedIPs : adresses fixes notées par VM Factory dans les VM données (réseau -> adresses).
func (c *Client) NotedIPs(vmids []int) map[string][]string {
	out := map[string][]string{}
	for _, id := range vmids {
		data, err := c.call(http.MethodGet, c.qemu(id)+"/config", nil)
		if err != nil {
			continue
		}
		var cfg struct {
			Description string `json:"description"`
		}
		if json.Unmarshal(data, &cfg) != nil {
			continue
		}
		for _, l := range strings.Split(cfg.Description, "\n") {
			if f := strings.Fields(strings.TrimSpace(l)); len(f) == 3 && f[0] == "vmf-ip:" {
				out[f[1]] = append(out[f[1]], f[2])
			}
		}
	}
	return out
}
