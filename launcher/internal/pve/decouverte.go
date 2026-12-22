package pve

// Découverte d'un nouveau serveur Proxmox (étape 2c) : empreinte du certificat, puis nœuds, stockages, ponts et
// pools visibles par le jeton, pour pré-remplir le formulaire « Ajouter un serveur » de la page.

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ProbeFingerprint lit l'empreinte du certificat présenté par un serveur HTTPS, SANS lui faire confiance :
// rien d'autre n'est envoyé. L'utilisateur doit la comparer à celle affichée par Proxmox avant de l'accepter.
func ProbeFingerprint(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("adresse invalide : https://<adresse>:8006 attendu (exemple : https://192.0.2.10:8006)")
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "8006")
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", host,
		&tls.Config{InsecureSkipVerify: true}) // lecture seule de l'empreinte, comparée ensuite par l'utilisateur
	if err != nil {
		return "", fmt.Errorf("Proxmox injoignable (%s) : %w", host, err)
	}
	defer conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", fmt.Errorf("le serveur n'a présenté aucun certificat")
	}
	return Fingerprint(certs[0].Raw), nil
}

// NodeInfo : ce qu'un nœud propose pour VM Factory.
type NodeInfo struct {
	Name       string   `json:"nom"`
	Online     bool     `json:"en_ligne"`
	VMStorages []string `json:"stockages_vm"`  // stockages qui acceptent des disques de VM (lvmthin et zfspool d'abord)
	ISOStores  []string `json:"stockages_iso"` // stockages qui acceptent des ISO
	Bridges    []string `json:"ponts"`
}

// Discovery : le résultat de la découverte.
type Discovery struct {
	Version string     `json:"version"`
	Nodes   []NodeInfo `json:"noeuds"`
	Pools   []string   `json:"pools"`
}

// Discover interroge le serveur avec le jeton. Une lecture refusée (droit manquant) laisse la liste vide.
func (c *Client) Discover() (Discovery, error) {
	var d Discovery
	v, err := c.Version()
	if err != nil {
		return d, err
	}
	d.Version = v

	data, err := c.call(http.MethodGet, "/nodes", nil)
	if err != nil {
		return d, err
	}
	var nodes []struct {
		Node   string `json:"node"`
		Status string `json:"status"`
	}
	_ = json.Unmarshal(data, &nodes)
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Node < nodes[j].Node })
	for _, n := range nodes {
		info := NodeInfo{Name: n.Node, Online: n.Status == "online", VMStorages: []string{}, ISOStores: []string{}, Bridges: []string{}}
		base := "/nodes/" + url.PathEscape(n.Node)
		if data, err := c.call(http.MethodGet, base+"/storage", url.Values{"enabled": {"1"}}); err == nil {
			var st []struct {
				Storage string `json:"storage"`
				Type    string `json:"type"`
				Content string `json:"content"`
			}
			_ = json.Unmarshal(data, &st)
			var thin, other []string
			for _, s := range st {
				content := "," + s.Content + ","
				if strings.Contains(content, ",images,") {
					if s.Type == "lvmthin" || s.Type == "zfspool" { // clones liés possibles : proposés en premier
						thin = append(thin, s.Storage)
					} else {
						other = append(other, s.Storage)
					}
				}
				if strings.Contains(content, ",iso,") {
					info.ISOStores = append(info.ISOStores, s.Storage)
				}
			}
			sort.Strings(thin)
			sort.Strings(other)
			sort.Strings(info.ISOStores)
			info.VMStorages = append(thin, other...)
		}
		if data, err := c.call(http.MethodGet, base+"/network", url.Values{"type": {"any_bridge"}}); err == nil {
			var br []struct {
				Iface string `json:"iface"`
			}
			_ = json.Unmarshal(data, &br)
			for _, b := range br {
				info.Bridges = append(info.Bridges, b.Iface)
			}
			sort.Strings(info.Bridges)
		}
		d.Nodes = append(d.Nodes, info)
	}
	d.Pools = []string{}
	if data, err := c.call(http.MethodGet, "/pools", nil); err == nil {
		var pools []struct {
			PoolID string `json:"poolid"`
		}
		_ = json.Unmarshal(data, &pools)
		for _, p := range pools {
			d.Pools = append(d.Pools, p.PoolID)
		}
		sort.Strings(d.Pools)
	}
	return d, nil
}

// AuditConfig : la même configuration, avec le jeton d'audit à la place du jeton principal.
func (c Config) AuditConfig() (Config, bool) {
	if c.AuditTokenID == "" || c.AuditTokenSecret == "" {
		return c, false
	}
	a := c
	a.TokenID, a.TokenSecret = c.AuditTokenID, c.AuditTokenSecret
	return a, true
}

// NormalizeURL : adresse d'un Proxmox telle qu'utilisée partout (empreinte, connexion, jeton) : espaces et « / »
// final retirés, port 8006 ajouté s'il manque (https://192.0.2.10 → https://192.0.2.10:8006). Une adresse qui ne
// se lit pas est rendue telle quelle : la vérification qui suit la refusera avec un message clair.
func NormalizeURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Port() != "" || (u.Path != "" && u.Path != "/") {
		return s
	}
	u.Host = net.JoinHostPort(u.Hostname(), "8006")
	return u.String()
}

// SetDefaults complète les valeurs facultatives (comme à la lecture du fichier).
func (c *Config) SetDefaults() {
	c.URL = NormalizeURL(c.URL)
	if c.Name == "" {
		c.Name = c.Node
	}
	if c.VMStorage == "" {
		c.VMStorage = "local-lvm"
	}
	if c.ModelUser == "" {
		c.ModelUser = "user"
	}
	if c.Bridges == nil {
		c.Bridges = map[string]string{}
	}
}

// WriteConfig écrit la configuration au format du fichier proxmox.toml (droits 600 : elle contient le secret
// du jeton), par un fichier temporaire renommé ensuite : un fichier à moitié écrit n'existe jamais.
func WriteConfig(path string, c Config) error {
	for _, v := range []string{c.Name, c.URL, c.Node, c.Pool, c.ISOStorage, c.VMStorage, c.TokenID, c.TokenSecret,
		c.Fingerprint, c.WANBridge, c.ModelUser, c.AuditTokenID, c.AuditTokenSecret, c.MajTokenID, c.MajTokenSecret} {
		if strings.ContainsAny(v, "\"\\\r\n#") {
			return fmt.Errorf("valeur refusée (guillemet, barre oblique inverse, # ou retour à la ligne) : %q", v)
		}
	}
	var b strings.Builder
	b.WriteString("# Serveur Proxmox déclaré depuis la page de VM Factory. Contient le SECRET du jeton : ne pas partager.\n")
	line := func(k, v string) { fmt.Fprintf(&b, "%s = \"%s\"\n", k, v) }
	line("nom", c.Name)
	line("url", c.URL)
	line("node", c.Node)
	line("pool", c.Pool)
	line("vm_storage", c.VMStorage)
	line("iso_storage", c.ISOStorage)
	line("wan_bridge", c.WANBridge)
	line("compte_modele", c.ModelUser)
	line("token_id", c.TokenID)
	line("token_secret", c.TokenSecret)
	line("fingerprint", c.Fingerprint)
	if c.AuditTokenID != "" {
		line("audit_token_id", c.AuditTokenID)
		line("audit_token_secret", c.AuditTokenSecret)
	}
	if c.MajTokenID != "" {
		line("maj_token_id", c.MajTokenID)
		line("maj_token_secret", c.MajTokenSecret)
	}
	b.WriteString("vmid_min = " + strconv.Itoa(c.VMIDMin) + "\n")
	b.WriteString("vmid_max = " + strconv.Itoa(c.VMIDMax) + "\n")
	if c.ReadOnly {
		b.WriteString("lecture_seule = true\n")
	}
	for _, x := range []struct {
		key string
		ids []int
	}{{"vm_adoptees", c.Adopted}, {"vm_suppression", c.DeleteOK}} {
		if len(x.ids) > 0 {
			ids := make([]string, len(x.ids))
			for i, id := range x.ids {
				ids[i] = strconv.Itoa(id)
			}
			line(x.key, strings.Join(ids, ","))
		}
	}
	if c.ConsoleURL != "" {
		line("url_console", c.ConsoleURL)
	}
	if len(c.ModelPools) > 0 {
		line("pools_modeles", strings.Join(c.ModelPools, ","))
	}
	if len(c.PfSenses) > 0 {
		ids := make([]int, 0, len(c.PfSenses))
		for id := range c.PfSenses {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			line("pfsense_"+strconv.Itoa(id), c.PfSenses[id].String())
		}
	}
	if len(c.Bridges) > 0 {
		keys := make([]string, 0, len(c.Bridges))
		for k := range c.Bridges {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("\n[reseaux]\n")
		for _, k := range keys {
			line(k, c.Bridges[k])
		}
	}
	if len(c.BridgeNames) > 0 {
		keys := make([]string, 0, len(c.BridgeNames))
		for k := range c.BridgeNames {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("\n[ponts]\n")
		for _, k := range keys {
			line(k, c.BridgeNames[k])
		}
	}
	if len(c.Addressing) > 0 {
		keys := make([]string, 0, len(c.Addressing))
		for k := range c.Addressing {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("\n[adressage]\n")
		for _, k := range keys {
			line(k, c.Addressing[k])
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
