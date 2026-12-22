package pve

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vmfactory/launcher/internal/plan"
)

// Durées maximales d'attente des tâches Proxmox.
const (
	cloneTimeout = 15 * time.Minute // clone lié : quelques secondes ; clone complet (repli) : plusieurs minutes
	shortTimeout = 3 * time.Minute  // démarrage, arrêt, envoi d'ISO, suppression
)

// Guest : une VM ou un modèle vu par Proxmox (liste /cluster/resources).
type Guest struct {
	VMID     int    `json:"vmid"`
	Name     string `json:"name"`
	Node     string `json:"node"`
	Pool     string `json:"pool"`
	Status   string `json:"status"`
	Template int    `json:"template"` // 1 = modèle
	Type     string `json:"type"`     // qemu (VM) ou lxc (conteneur)
	Uptime   int64  `json:"uptime"`   // secondes depuis le démarrage
}

// Version : version de Proxmox VE (sert aussi à vérifier le jeton et l'empreinte).
func (c *Client) Version() (string, error) {
	data, err := c.call(http.MethodGet, "/version", nil)
	if err != nil {
		return "", err
	}
	var v struct {
		Version string `json:"version"`
		Release string `json:"release"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return "", err
	}
	return v.Version, nil
}

// Guests : VM et modèles que le jeton a le droit de voir (en pratique : ceux du pool).
func (c *Client) Guests() ([]Guest, error) {
	data, err := c.call(http.MethodGet, "/cluster/resources", url.Values{"type": {"vm"}})
	if err != nil {
		return nil, err
	}
	var gs []Guest
	if err := json.Unmarshal(data, &gs); err != nil {
		return nil, fmt.Errorf("liste des VM illisible : %w", err)
	}
	sort.Slice(gs, func(i, j int) bool { return gs[i].VMID < gs[j].VMID })
	return gs, nil
}

// OnNode : la VM est-elle sur le nœud de ce serveur ? Dans un cluster, la liste (/cluster/resources) et le pool
// couvrent tous les nœuds ; VM Factory n'affiche et ne touche que les VM du nœud choisi pour ce serveur.
func (c *Client) OnNode(g Guest) bool {
	return c.cfg.Node == "" || g.Node == "" || g.Node == c.cfg.Node
}

// Guest renvoie une VM ou un modèle par son numéro.
func (c *Client) Guest(vmid int) (Guest, error) {
	gs, err := c.Guests()
	if err != nil {
		return Guest{}, err
	}
	for _, g := range gs {
		if g.VMID == vmid {
			return g, nil
		}
	}
	return Guest{}, fmt.Errorf("VM %d introuvable (ou invisible pour le jeton : est-elle dans le pool %q ?)", vmid, c.cfg.Pool)
}

// ErrOutPool : une VM adoptée hors du pool ne vient pas de VM Factory : sa suppression est bloquée tant que l'utilisateur
// ne l'a pas activée pour elle.
var ErrOutPool = errors.New("cette VM est hors du pool de VM Factory : sa suppression est bloquée tant que vous ne l'avez pas activée")

// Template vérifie que vmid est bien un modèle du pool de VM Factory.
func (c *Client) Template(vmid int) (Guest, error) {
	g, err := c.Guest(vmid)
	if err != nil {
		return g, err
	}
	if !c.OnNode(g) {
		return g, fmt.Errorf("le modèle %d (%s) est sur le nœud %s, pas sur %s : dans un cluster, chaque serveur "+
			"de la page n'utilise que les modèles de son nœud", vmid, g.Name, g.Node, c.cfg.Node)
	}
	if g.Template != 1 {
		return g, fmt.Errorf("%d (%s) n'est pas un modèle : sur le Proxmox, « qm template %d » après avoir préparé l'image", vmid, g.Name, vmid)
	}
	if !c.cfg.IsModelPool(g.Pool) {
		return g, fmt.Errorf("le modèle %d n'est pas dans le pool %q ni dans un pool de modèles ajouté (s'il y est bien dans l'interface web, "+
			"il manque au rôle VMFactory le droit Pool.Audit, sans lequel Proxmox cache le pool : "+
			"pveum role modify VMFactory --append 1 --privs \"Pool.Audit Pool.Allocate\")", vmid, c.cfg.Pool)
	}
	return g, nil
}

// owned : garde-fou. VM Factory n'agit QUE sur ses propres VM (dans le pool ET dans la plage de numéros réservée) et sur
// celles que l'utilisateur lui a confiées une à une (« Adopter »).
func (c *Client) owned(vmid int) (Guest, error) {
	if !c.cfg.InScope(vmid) {
		return Guest{}, fmt.Errorf("refusé : la VM %d est hors de la plage réservée à VM Factory (%d-%d) et n'a pas été adoptée", vmid, c.cfg.VMIDMin, c.cfg.VMIDMax)
	}
	g, err := c.Guest(vmid)
	if err != nil {
		return g, err
	}
	if !c.cfg.Manages(g) {
		return g, fmt.Errorf("refusé : la VM %d (%s) n'est pas une VM du pool %q et n'a pas été adoptée", vmid, g.Name, c.cfg.Pool)
	}
	if !c.OnNode(g) {
		return g, fmt.Errorf("refusé : la VM %d (%s) est sur le nœud %s, pas sur %s", vmid, g.Name, g.Node, c.cfg.Node)
	}
	return g, nil
}

// FreeVMID : premier numéro libre de la plage réservée.
// Les numéros des VM invisibles pour le jeton (hors pool) sont inconnus : en cas de conflit, le clonage échoue
// proprement (« VM 8000 already exists ») et on réessaie avec le numéro suivant (voir CloneFree).
func (c *Client) FreeVMID(skip map[int]bool) (int, error) {
	gs, err := c.Guests()
	if err != nil {
		return 0, err
	}
	used := map[int]bool{}
	for _, g := range gs {
		used[g.VMID] = true
	}
	for id := c.cfg.VMIDMin; id <= c.cfg.VMIDMax; id++ {
		if !used[id] && !skip[id] {
			return id, nil
		}
	}
	return 0, fmt.Errorf("plus aucun numéro libre entre %d et %d", c.cfg.VMIDMin, c.cfg.VMIDMax)
}

func (c *Client) qemu(vmid int) string {
	return "/nodes/" + url.PathEscape(c.cfg.Node) + "/qemu/" + strconv.Itoa(vmid)
}

// CloneFree crée un clone LIÉ du modèle tmpl, nommé name, dans le pool, et renvoie son numéro.
// Clone lié : instantané, ne copie pas le disque (le modèle doit rester présent tant que le clone existe).
func (c *Client) CloneFree(tmpl int, name string) (int, error) {
	if _, err := c.Template(tmpl); err != nil {
		return 0, err
	}
	tried := map[int]bool{}
	for attempt := 0; attempt < 5; attempt++ {
		id, err := c.FreeVMID(tried)
		if err != nil {
			return 0, err
		}
		tried[id] = true
		err = c.do(http.MethodPost, c.qemu(tmpl)+"/clone", url.Values{
			"newid": {strconv.Itoa(id)}, "name": {name}, "pool": {c.cfg.Pool}, "full": {"0"},
		}, cloneTimeout)
		if err == nil {
			return id, nil
		}
		if !strings.Contains(err.Error(), "already exists") { // autre erreur que « numéro pris » : on arrête
			return 0, err
		}
	}
	return 0, fmt.Errorf("clonage impossible : numéros déjà pris par des VM hors du pool, élargissez la plage")
}

// SetConfig modifie la configuration d'une VM de VM Factory (processeurs, mémoire, cartes, CD…).
func (c *Client) SetConfig(vmid int, v url.Values) error {
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	return c.do(http.MethodPut, c.qemu(vmid)+"/config", v, shortTimeout)
}

// NetValue : valeur Proxmox d'une carte réseau (ex. « e1000,bridge=vmbr101 ») pour une carte du plan.
func (c *Client) NetValue(model string, n plan.NIC) (string, error) {
	bridge := c.cfg.WANBridge
	if n.Kind == "internal" {
		bridge = c.cfg.Bridges[n.Net]
		if bridge == "" {
			return "", fmt.Errorf("aucun pont Proxmox pour le réseau %q : ajoutez-le dans la section [reseaux] du fichier de configuration", n.Net)
		}
	}
	if model == "" {
		model = "e1000"
	}
	return model + ",bridge=" + bridge, nil
}

// ISOName : nom du CD de configuration d'une VM sur le stockage ISO.
func ISOName(vmid int) string { return fmt.Sprintf("vmf-%d-labcfg.iso", vmid) }

// ISOVolume : identifiant Proxmox de ce CD (ex. « local:iso/vmf-8000-labcfg.iso »), à mettre dans ide2.
func (c *Client) ISOVolume(name string) string { return c.cfg.ISOStorage + ":iso/" + name }

// UploadISO envoie un CD (LABCFG) sur le stockage ISO. Un CD du même nom est remplacé.
func (c *Client) UploadISO(name string, data []byte) error {
	path := "/nodes/" + url.PathEscape(c.cfg.Node) + "/storage/" + url.PathEscape(c.cfg.ISOStorage) + "/upload"
	resp, err := c.upload(path, map[string]string{"content": "iso"}, "filename", name, data)
	if err != nil {
		return err
	}
	return c.waitIfTask(resp, shortTimeout)
}

// DeleteISO supprime un CD de configuration (sans erreur s'il n'existe déjà plus).
func (c *Client) DeleteISO(name string) error {
	if !strings.HasPrefix(name, "vmf-") { // garde-fou : jamais d'autre ISO que celles de VM Factory
		return fmt.Errorf("refusé : %q n'est pas un CD de VM Factory", name)
	}
	path := "/nodes/" + url.PathEscape(c.cfg.Node) + "/storage/" + url.PathEscape(c.cfg.ISOStorage) +
		"/content/" + url.PathEscape(c.ISOVolume(name))
	err := c.do(http.MethodDelete, path, nil, shortTimeout)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// Status : « running », « stopped »… de l'une des VM de VM Factory.
func (c *Client) Status(vmid int) (string, error) {
	g, err := c.owned(vmid)
	return g.Status, err
}

// Start démarre une VM de VM Factory.
func (c *Client) Start(vmid int) error {
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	return c.do(http.MethodPost, c.qemu(vmid)+"/status/start", nil, shortTimeout)
}

// Stop arrête une VM en une seule demande : arrêt propre (agent invité ou ACPI), puis forcé, 60 s au plus.
//
// VM Linux dont l'agent ne répond pas : Proxmox appuie sur le bouton d'alimentation, et certains bureaux (XFCE…) ouvrent
// alors un menu et attendent un clic. Après 30 s, l'arrêt est donc demandé au noyau (kernelOff) avant d'être forcé.
func (c *Client) Stop(vmid int) error {
	g, err := c.owned(vmid)
	if err != nil {
		return err
	}
	if c.AgentPing(vmid) == nil || !c.isLinux(vmid) {
		return c.do(http.MethodPost, c.qemu(vmid)+"/status/shutdown",
			url.Values{"timeout": {"60"}, "forceStop": {"1"}}, shortTimeout)
	}
	err = c.do(http.MethodPost, c.qemu(vmid)+"/status/shutdown", url.Values{"timeout": {"30"}}, shortTimeout)
	var apiErr *APIError
	if err == nil || errors.As(err, &apiErr) { // arrêtée, ou demande refusée par Proxmox
		return err
	}
	if c.kernelOff(vmid, g.Status) {
		return nil
	}
	return c.do(http.MethodPost, c.qemu(vmid)+"/status/stop", nil, shortTimeout)
}

// kernelOff demande au noyau Linux d'écrire les données sur le disque, de passer les disques en lecture seule puis
// d'éteindre (touches « SysRq » s, u, o, envoyées au clavier de la VM). Aucun bureau ne peut les retenir. Selon le
// système, tout ou partie est accepté (AlmaLinux : l'écriture seulement). Vrai si la VM s'est éteinte.
func (c *Client) kernelOff(vmid int, status string) bool {
	for _, k := range []string{"s", "u", "o"} {
		if c.liveStatus(vmid, status) == "stopped" {
			return true
		}
		if _, err := c.call(http.MethodPut, c.qemu(vmid)+"/sendkey", url.Values{"key": {"alt-sysrq-" + k}}); err != nil {
			return false // droit VM.Console absent, par exemple
		}
		time.Sleep(2 * c.Wait)
	}
	for i := 0; i < 8; i++ {
		if c.liveStatus(vmid, status) == "stopped" {
			return true
		}
		time.Sleep(c.Wait)
	}
	return false
}

// isLinux : type de système déclaré dans Proxmox (l24, l26). Illisible : non, l'arrêt habituel est utilisé.
func (c *Client) isLinux(vmid int) bool {
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/config", nil)
	var cfg struct {
		OS string `json:"ostype"`
	}
	return err == nil && json.Unmarshal(data, &cfg) == nil && strings.HasPrefix(cfg.OS, "l2")
}

// liveStatus : état en direct d'une VM (status/current) ; en cas d'échec, l'état connu par ailleurs.
func (c *Client) liveStatus(vmid int, fallback string) string {
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/status/current", nil)
	var st struct {
		Status string `json:"status"`
	}
	if err != nil || json.Unmarshal(data, &st) != nil || st.Status == "" {
		return fallback
	}
	return st.Status
}

// Destroy arrête puis supprime une VM de VM Factory, son disque et son CD de configuration.
func (c *Client) Destroy(vmid int) error {
	g, err := c.owned(vmid)
	if err != nil {
		return err
	}
	if !c.cfg.CanDelete(g) {
		return ErrOutPool
	}
	if c.liveStatus(vmid, g.Status) != "stopped" { // état en direct : la liste générale peut avoir 10 s de retard
		if err := c.do(http.MethodPost, c.qemu(vmid)+"/status/stop", nil, shortTimeout); err != nil {
			return err
		}
	}
	// Le CD de configuration n'est encore sur le stockage que si la création s'est arrêtée avant de l'éjecter (il
	// est alors dans le lecteur). Sinon rien à supprimer : une VM qui ne vient pas de VM Factory (adoptée, ou
	// entrée dans la plage) n'en a pas, et le jeton peut ne pas avoir le droit d'y toucher (Datastore.Allocate).
	withCD := c.InDrive(vmid, ISOName(vmid))
	withPf := c.InDrive(vmid, EmptyISOName(vmid)) || c.InDrive(vmid, fmt.Sprintf("vmf-%d-patch.iso", vmid)) // pfSense
	if err := c.do(http.MethodDelete, c.qemu(vmid),
		url.Values{"purge": {"1"}, "destroy-unreferenced-disks": {"1"}}, shortTimeout); err != nil {
		return err
	}
	if withPf || withCD { // CD vide et modification en attente d'un pfSense
		_ = c.DeleteISO(EmptyISOName(vmid))
		_ = c.DeleteISO(fmt.Sprintf("vmf-%d-patch.iso", vmid))
	}
	if !withCD {
		return nil
	}
	if err := c.DeleteISO(ISOName(vmid)); err != nil {
		return fmt.Errorf("VM %d supprimée, mais son CD de configuration est resté sur le stockage : %w", vmid, err)
	}
	return nil
}

// EmptyISOName : CD vide laissé dans le lecteur d'un pfSense.
func EmptyISOName(vmid int) string { return fmt.Sprintf("vmf-%d-vide.iso", vmid) }

// InDrive : ce CD de VM Factory est-il dans un lecteur de la VM ? Configuration illisible : on suppose que oui, pour
// ne pas laisser de trace sur le stockage.
func (c *Client) InDrive(vmid int, iso string) bool {
	in, err := c.DriveHas(vmid, iso)
	return in || err != nil
}

// DriveHas : comme InDrive, avec l'erreur si la configuration de la VM est illisible.
func (c *Client) DriveHas(vmid int, iso string) (bool, error) {
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/config", nil)
	if err != nil {
		return false, err
	}
	var cfg map[string]interface{}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return false, err
	}
	for _, v := range cfg {
		if s, ok := v.(string); ok && strings.Contains(s, "iso/"+iso) {
			return true, nil
		}
	}
	return false, nil
}

// AgentIPv4 : adresses IPv4 de la VM, données par l'agent invité QEMU (vide tant qu'il ne répond pas).
func (c *Client) AgentIPv4(vmid int) ([]string, error) {
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/agent/network-get-interfaces", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Result []struct {
			Name string `json:"name"`
			IPs  []struct {
				Addr string `json:"ip-address"`
				Type string `json:"ip-address-type"`
			} `json:"ip-addresses"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	var ips []string
	for _, itf := range out.Result {
		for _, a := range itf.IPs {
			if a.Type == "ipv4" && !strings.HasPrefix(a.Addr, "127.") {
				ips = append(ips, a.Addr)
			}
		}
	}
	return ips, nil
}

// AgentReadFile lit un fichier de la VM par l'agent invité (16 Mio au plus).
func (c *Client) AgentReadFile(vmid int, path string) (string, error) {
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/agent/file-read", url.Values{"file": {path}})
	if err != nil {
		return "", err
	}
	var out struct {
		Content   string `json:"content"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return fixLatin1(out.Content), nil
}

// fixLatin1 répare un texte UTF-8 que l'API a décodé octet par octet (« RÃ©seau » au lieu de « Réseau ») :
// constaté avec Proxmox VE 9.2 sur agent/file-read. Un texte déjà correct est rendu tel quel.
func fixLatin1(s string) string {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xFF { // caractère impossible dans un texte mal décodé : le texte est déjà correct
			return s
		}
		b = append(b, byte(r))
	}
	if !utf8.Valid(b) || string(b) == s {
		return s
	}
	return string(b)
}

// AgentWriteFile écrit un fichier dans une VM de VM Factory par l'agent invité (droit VM.GuestAgent.FileWrite) :
// c'est ainsi que les réglages arrivent dans la VM quand le jeton ne peut pas envoyer de CD (pas d'envoi d'ISO).
// Le contenu est du texte (au plus 60 Kio, limite de Proxmox).
func (c *Client) AgentWriteFile(vmid int, path string, content []byte) error {
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	if base64.StdEncoding.EncodedLen(len(content)) > 61440 {
		return fmt.Errorf("fichier %s trop gros pour l'agent invité (%d octets, 61440 au plus)", path, len(content))
	}
	if err := c.agentReady(vmid); err != nil {
		return err
	}
	// Contenu encodé en base64 par VM Factory (encode=0) : seuls des caractères ASCII passent par le canal de
	// l'agent, même si le fichier contient des accents (l'agent lab-init.sh en contient).
	_, err := c.call(http.MethodPost, c.qemu(vmid)+"/agent/file-write", url.Values{"file": {path},
		"content": {base64.StdEncoding.EncodeToString(content)}, "encode": {"0"}})
	return err
}

// Reboot redémarre une VM de VM Factory (arrêt propre par ACPI ou l'agent invité).
func (c *Client) Reboot(vmid int) error {
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	return c.do(http.MethodPost, c.qemu(vmid)+"/status/reboot", url.Values{"timeout": {"120"}}, shortTimeout)
}

// CurrentStatus : état en direct d'une VM (status/current, sans le retard de la liste des ressources) ; vide si
// illisible.
func (c *Client) CurrentStatus(vmid int) string { return c.liveStatus(vmid, "") }
