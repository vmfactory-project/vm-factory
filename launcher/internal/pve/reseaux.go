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

	"vmfactory/launcher/internal/model"
)

// Réseaux internes sur Proxmox : chaque réseau du plan (lan_server, lan_client, lan_dmz) est relié à un pont ou un
// VNet qui EXISTE déjà, choisi par l'utilisateur (VM Factory n'en crée aucun). Les VM qui y sont branchées reçoivent
// une adresse fixe de ce réseau (ou le DHCP) ; la passerelle est celle du routeur du réseau (pfSense).

// PlanNets : réseaux internes connus, dans l'ordre du plan (le 1er est le « LAN » de pfSense).
var PlanNets = []string{"lan_server", "lan_client", "lan_dmz"}

// DefaultSubnets : adressage par défaut, le même que celui du mode local.
var DefaultSubnets = map[string]model.Subnet{
	"lan_server": {Name: "lan_server", CIDR: "10.10.10.0/24", Gateway: "10.10.10.1"},
	"lan_client": {Name: "lan_client", CIDR: "10.10.20.0/24", Gateway: "10.10.20.1"},
	"lan_dmz":    {Name: "lan_dmz", CIDR: "10.10.30.0/24", Gateway: "10.10.30.1"},
}

// Subnet : adressage d'un réseau interne (celui du fichier, sinon celui par défaut).
func (c Config) Subnet(name string) model.Subnet {
	s := DefaultSubnets[name]
	if v := strings.Fields(c.Addressing[name]); len(v) == 2 {
		s.CIDR, s.Gateway = v[0], v[1]
	}
	return s
}

// PlanSubnets : adressage de tous les réseaux du plan, dans l'ordre (pour plan.Resolve).
func (c Config) PlanSubnets() []model.Subnet {
	out := []model.Subnet{}
	for _, n := range PlanNets {
		out = append(out, c.Subnet(n))
	}
	return out
}

// InternalNet : réseau interne choisi pour ce serveur (relié à un pont) ?
func (c Config) InternalNet(name string) bool {
	for _, n := range PlanNets {
		if n == name {
			return c.Bridges[name] != ""
		}
	}
	return false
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
