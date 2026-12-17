// Package plan transforme la demande de l'utilisateur (LabRequest) en laboratoire
// concret : réseaux, adresses IP statiques, cartes réseau de chaque VM et
// fichiers du "CD de configuration" que l'agent de la VM lira au démarrage.
package plan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"

	"vmfactory/launcher/internal/model"
)

// NIC : une carte réseau d'une VM.
type NIC struct {
	Kind string // "nat", "bridged" (pont sur la carte réseau du PC) ou "internal"
	Net  string // nom logique du réseau interne (lan_client...) ; vide pour nat
	// InternalName : nom unique du réseau interne pour ce labo.
	InternalName string
}

type VM struct {
	Req         model.VMRequest
	Tmpl        model.Template
	Name        string // nom d'hôte (= nom de la VM dans l'hyperviseur, préfixé par le labo)
	DisplayName string
	CPUs, MemMB int
	DiskGB      int // 0 = taille du template ; sinon taille demandée (plus grande)
	NICs        []NIC
	IP          string // vide = DHCP
	Login       string // VM Linux : compte de connexion (créé par l'agent à partir du compte du template)
	ConfigFiles map[string][]byte
}

type Lab struct {
	Name       string
	ID         string // identifiant court unique (hash) utilisé pour nommer réseaux et dossiers
	Hypervisor string
	Subnets    []model.Subnet
	HasRouter  bool
	VMs        []*VM
	ShortNets  bool // réseaux « vmfactory-<réseau> » (voir model.LabRequest.ShortNets)
}

var (
	reUser    = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)                      // nom d'utilisateur Linux
	reHost    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,13}[A-Za-z0-9])?$`) // ≤15 car. : compatible NetBIOS/Windows
	reLabName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,23}$`)
)

// EnvPrefix : nom des « environnements » de la version 2 (un par hyperviseur : env-virtualbox, env-vmware).
const EnvPrefix = "env-"

// TemplateDiskGB : taille du disque d'un template, en Go (arrondie au-dessus), 0 si inconnue.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func TemplateDiskGB(t model.Template) int {
	if t.Disk.VirtualSize <= 0 {
		return 0
	}
	return int((t.Disk.VirtualSize + 1<<30 - 1) >> 30)
}

// ScriptFetcher retourne le contenu d'un script de fonctionnalité (chemin relatif serveur).
type ScriptFetcher func(rel string) ([]byte, error)

func find[T any](xs []T, pred func(T) bool) (T, bool) {
	var z T
	for _, x := range xs {
		if pred(x) {
			return x, true
		}
	}
	return z, false
}

// Resolve valide la demande et construit le laboratoire.
func Resolve(cat model.Catalog, req model.LabRequest, fetch ScriptFetcher) (*Lab, error) {
	if !reLabName.MatchString(req.Name) {
		return nil, fmt.Errorf("nom de laboratoire invalide %q (lettres, chiffres, - et _, 24 max)", req.Name)
	}
	// proxmox : VM créées sur un serveur Proxmox VE (même plan réseau ; « nat » = pont vers la box, voir internal/pve)
	if req.Hypervisor != "virtualbox" && req.Hypervisor != "vmware" && req.Hypervisor != "proxmox" {
		return nil, fmt.Errorf("hyperviseur inconnu %q", req.Hypervisor)
	}
	if len(req.VMs) == 0 {
		return nil, fmt.Errorf("aucune VM demandée")
	}
	sum := sha256.Sum256([]byte(req.Name))
	lab := &Lab{Name: req.Name, ID: hex.EncodeToString(sum[:3]), Hypervisor: req.Hypervisor, ShortNets: req.ShortNets}

	lab.Subnets = cat.Network.Subnets
	if len(req.Subnets) > 0 {
		lab.Subnets = req.Subnets
	}
	prefixes := map[string]netip.Prefix{}
	for _, s := range lab.Subnets {
		p, err := netip.ParsePrefix(s.CIDR)
		if err != nil || !p.Addr().Is4() {
			return nil, fmt.Errorf("réseau %s : CIDR invalide %q", s.Name, s.CIDR)
		}
		gw, err := netip.ParseAddr(s.Gateway)
		if err != nil || !p.Contains(gw) {
			return nil, fmt.Errorf("réseau %s : passerelle %q hors du réseau %s", s.Name, s.Gateway, s.CIDR)
		}
		prefixes[s.Name] = p.Masked()
	}

	used := map[string]map[netip.Addr]string{} // réseau -> adresses prises
	for _, s := range lab.Subnets {
		gw, _ := netip.ParseAddr(s.Gateway)
		used[s.Name] = map[netip.Addr]string{gw: "pfSense"}
	}

	names := map[string]bool{}
	routers := 0
	// VM déjà présentes dans l'environnement : noms et adresses réservés
	for _, r := range req.Reserved {
		names[strings.ToLower(r.Name)] = true
		if a, err := netip.ParseAddr(r.IP); err == nil {
			if m, ok := used[r.Subnet]; ok {
				m[a] = r.Name
			}
		}
	}
	if req.RouterExists {
		routers = 1
		lab.HasRouter = true
	}
	for _, r := range req.VMs {
		t, ok := find(cat.Templates, func(t model.Template) bool { return t.ID == r.Template })
		if !ok {
			return nil, fmt.Errorf("VM %q : template inconnu %q", r.Name, r.Template)
		}
		if !reHost.MatchString(r.Name) {
			return nil, fmt.Errorf("nom de VM invalide %q (≤15 caractères, lettres/chiffres/tiret)", r.Name)
		}
		if names[strings.ToLower(r.Name)] {
			return nil, fmt.Errorf("le nom %q est déjà utilisé", r.Name)
		}
		names[strings.ToLower(r.Name)] = true
		if t.Role == "router" {
			if req.RouterExists {
				return nil, fmt.Errorf("pfSense est déjà installé")
			}
			routers++
			lab.HasRouter = true
		}
		v := &VM{Req: r, Tmpl: t, Name: r.Name, ConfigFiles: map[string][]byte{}}
		v.DisplayName = fmt.Sprintf("vmf-%s-%s", lab.Name, r.Name)
		if strings.HasPrefix(lab.Name, EnvPrefix) { // environnement (v2) : un seul par hyperviseur, nom court
			v.DisplayName = "vmf-" + r.Name
		}
		v.CPUs, v.MemMB = t.HW.CPUs, t.HW.MemoryMB
		if r.CPUs > 0 {
			v.CPUs = r.CPUs
		}
		if r.MemoryMB > 0 {
			v.MemMB = r.MemoryMB
		}
		if r.DiskGB > 0 && t.Role != "router" {
			base := TemplateDiskGB(t)
			if base > 0 && r.DiskGB < base {
				return nil, fmt.Errorf("VM %q : le disque fait déjà %d Go, il ne peut pas être réduit", r.Name, base)
			}
			if r.DiskGB > base {
				v.DiskGB = r.DiskGB
			}
		}
		lab.VMs = append(lab.VMs, v)
	}
	if routers > 1 {
		return nil, fmt.Errorf("un seul routeur pfSense par laboratoire")
	}

	// Cartes réseau et adresses
	for _, v := range lab.VMs {
		if v.Tmpl.Role == "router" {
			v.NICs = append(v.NICs, NIC{Kind: "nat"})
			for _, s := range lab.Subnets {
				v.NICs = append(v.NICs, NIC{Kind: "internal", Net: s.Name, InternalName: internalName(lab, s.Name)})
			}
			if len(v.NICs) > v.Tmpl.HW.MaxNICs && v.Tmpl.HW.MaxNICs > 0 {
				return nil, fmt.Errorf("pfSense : %d cartes demandées, template limité à %d", len(v.NICs), v.Tmpl.HW.MaxNICs)
			}
			continue
		}
		sn := v.Req.Subnet
		if sn == "" {
			v.NICs = []NIC{{Kind: "nat"}}
			if v.Req.Bridged {
				v.NICs = []NIC{{Kind: "bridged"}}
			}
			continue
		}
		if !lab.HasRouter {
			return nil, fmt.Errorf("VM %q : un réseau interne (%s) nécessite une VM pfSense dans le laboratoire", v.Name, sn)
		}
		pfx, ok := prefixes[sn]
		if !ok {
			return nil, fmt.Errorf("VM %q : réseau inconnu %q", v.Name, sn)
		}
		if v.Req.Bridged {
			return nil, fmt.Errorf("VM %q : le mode Bridge ne concerne que les VM hors des réseaux de pfSense", v.Name)
		}
		v.NICs = []NIC{{Kind: "internal", Net: sn, InternalName: internalName(lab, sn)}}
		if v.Req.DHCP {
			if v.Req.IP != "" {
				return nil, fmt.Errorf("VM %q : choisissez une IP statique OU le DHCP, pas les deux", v.Name)
			}
			continue // adresse fournie par un serveur DHCP du réseau
		}
		var addr netip.Addr
		if v.Req.IP != "" {
			a, err := netip.ParseAddr(v.Req.IP)
			if err != nil || !pfx.Contains(a) {
				return nil, fmt.Errorf("VM %q : IP %q invalide ou hors de %s", v.Name, v.Req.IP, pfx)
			}
			if a == pfx.Addr() || a == lastAddr(pfx) {
				return nil, fmt.Errorf("VM %q : %s est l'adresse réseau ou de diffusion", v.Name, a)
			}
			if who, taken := used[sn][a]; taken {
				return nil, fmt.Errorf("VM %q : IP %s déjà utilisée par %s", v.Name, a, who)
			}
			addr = a
			used[sn][a] = v.Name
		}
		v.IP = addr.String()
		if !addr.IsValid() {
			v.IP = ""
		}
	}
	// Attribution automatique (à partir de .10) pour les VM sans IP
	for _, v := range lab.VMs {
		if v.Tmpl.Role == "router" || v.Req.Subnet == "" || v.Req.DHCP || v.IP != "" {
			continue
		}
		pfx := prefixes[v.Req.Subnet]
		a := pfx.Addr()
		for i := 0; i < 10; i++ {
			a = a.Next()
		}
		for ; pfx.Contains(a) && a != lastAddr(pfx); a = a.Next() {
			if _, taken := used[v.Req.Subnet][a]; !taken {
				break
			}
		}
		if !pfx.Contains(a) || a == lastAddr(pfx) {
			return nil, fmt.Errorf("réseau %s plein", v.Req.Subnet)
		}
		used[v.Req.Subnet][a] = v.Name
		v.IP = a.String()
	}

	// Fichiers de config de chaque VM
	for _, v := range lab.VMs {
		if err := buildConfig(cat, req, lab, v, prefixes, fetch); err != nil {
			return nil, err
		}
	}
	return lab, nil
}

// Réseau interne de l'hyperviseur (nom invisible pour l'utilisateur). Ne plus le changer : des VM ajoutées plus tard
// seraient coupées du pfSense déjà installé dans le même environnement.
// trunc15 : Windows ne garde que 15 caractères pour un nom NetBIOS (machine ou domaine).
func trunc15(s string) string {
	if len(s) > 15 {
		return s[:15]
	}
	return s
}

func hasStr(list []string, x string) bool {
	for _, y := range list {
		if y == x {
			return true
		}
	}
	return false
}

// internalName : nom du réseau interne dans l'hyperviseur. « vmfactory-lan_server » pour les environnements récents :
// lisible, et assez particulier pour qu'aucune VM étrangère à VM Factory ne s'y branche par hasard.
func internalName(l *Lab, net string) string {
	if l.ShortNets {
		return "vmfactory-" + net
	}
	return fmt.Sprintf("vmf-%s-%s", l.ID, net)
}

func lastAddr(p netip.Prefix) netip.Addr {
	a := p.Masked().Addr().As4()
	host := 32 - p.Bits()
	for i := 0; i < host; i++ {
		a[3-i/8] |= 1 << (i % 8)
	}
	return netip.AddrFrom4(a)
}

// ---------- Fichiers de configuration pour l'agent ----------

type featCfg struct {
	ID     string            `json:"id"`
	Params map[string]string `json:"params"`
}

type netCfg struct {
	Mode    string   `json:"mode"` // static | dhcp
	IP      string   `json:"ip,omitempty"`
	Prefix  int      `json:"prefix,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
}

type agentCfg struct {
	InstanceID    string         `json:"instance_id"`
	Lab           string         `json:"lab"`
	Hostname      string         `json:"hostname"`
	Role          string         `json:"role"`
	User          string         `json:"user"`
	LoginUser     string         `json:"login_user,omitempty"` // Linux : nom choisi pour le compte « user » (renommé par l'agent)
	AdminPassword string         `json:"admin_password"`
	Network       netCfg         `json:"network"`
	Features      []featCfg      `json:"features"`
	Subnets       []model.Subnet `json:"subnets,omitempty"` // plan d'adressage derrière pfSense (pfSense, serveur DHCP qui sert un autre réseau)
}

func buildConfig(cat model.Catalog, req model.LabRequest, lab *Lab, v *VM, prefixes map[string]netip.Prefix, fetch ScriptFetcher) error {
	pass := req.AdminPass
	if pass == "" {
		pass = v.Tmpl.Password
	}
	login := ""
	if (v.Tmpl.OS == "linux" || v.Tmpl.OS == "windows") && v.Tmpl.Role != "router" {
		// compte choisi par l'utilisateur, sinon compte par défaut du lanceur (model.LocalAccount : user / P@ssw0rd), sinon celui du template.
		// Linux : l'agent renomme le compte du template. Windows : le compte du template reçoit le mot de passe et la
		// fonctionnalité automatique « default-account » crée ce compte (administrateur local).
		if v.Tmpl.OS == "linux" {
			login = first(v.Req.User, cat.Account.User, v.Tmpl.User)
			pass = first(v.Req.Password, cat.Account.Password, v.Tmpl.Password)
		} else {
			login = first(v.Req.User, cat.Account.User) // compte supplémentaire ; vide = seulement celui du template
			pass = first(v.Req.Password, cat.Account.Password, pass)
			if strings.EqualFold(login, v.Tmpl.User) {
				login = ""
			}
		}
		if login != "" && (!reUser.MatchString(login) || reservedUsers[login]) {
			return fmt.Errorf("VM %s : nom d'utilisateur %q invalide (minuscules, chiffres, - et _, 32 caractères au plus ; pas un compte système)", v.Name, login)
		}
		if strings.ContainsAny(pass, "\n\r") {
			return fmt.Errorf("VM %s : mot de passe invalide", v.Name)
		}
		v.Login = login
	}
	id := sha256.Sum256([]byte(lab.Name + "/" + v.Name + "/" + v.Tmpl.Version))
	cfg := agentCfg{
		InstanceID: hex.EncodeToString(id[:8]), Lab: lab.Name, Hostname: v.Name,
		Role: v.Tmpl.Role, User: v.Tmpl.User, LoginUser: login, AdminPassword: pass,
		Network: netCfg{Mode: "dhcp"},
	}
	if v.IP != "" {
		s, _ := find(lab.Subnets, func(s model.Subnet) bool { return s.Name == v.Req.Subnet })
		dns := cat.Network.DNS
		if dns == "" {
			dns = s.Gateway
		}
		if d := v.Req.Params["net.dns"]; d != "" {
			dns = d
		}
		cfg.Network = netCfg{Mode: "static", IP: v.IP, Prefix: prefixes[v.Req.Subnet].Bits(), Gateway: s.Gateway, DNS: strings.Split(dns, ",")}
	}
	if v.Tmpl.Role == "router" || v.Req.Subnet != "" {
		cfg.Subnets = lab.Subnets
	}

	// Fonctionnalités demandées
	seen := map[string]bool{}
	// Fonctionnalités automatiques (ex. outils invités sous Windows) : en premier, avant les rôles qui redémarrent la VM
	want := []string{}
	if v.Tmpl.Role != "router" {
		for _, f := range cat.Features {
			if _, ok := f.Scripts[v.Tmpl.OS]; ok && f.Auto && model.FamilyOK(f.Families, v.Tmpl) {
				want = append(want, f.ID)
			}
		}
	}
	want = append(want, v.Req.Features...)
	for _, fid := range want {
		if seen[fid] {
			continue
		}
		seen[fid] = true
		f, ok := find(cat.Features, func(f model.Feature) bool { return f.ID == fid })
		if !ok {
			return fmt.Errorf("VM %s : fonctionnalité inconnue %q", v.Name, fid)
		}
		script, ok := f.Scripts[v.Tmpl.OS]
		if !ok {
			return fmt.Errorf("VM %s : la fonctionnalité %q n'existe pas pour %s", v.Name, f.Name, v.Tmpl.OS)
		}
		if !model.FamilyOK(f.Families, v.Tmpl) {
			return fmt.Errorf("VM %s : la fonctionnalité %q n'est pas encore prévue pour %s", v.Name, f.Name, v.Tmpl.Name)
		}
		for _, other := range want {
			g, ok := find(cat.Features, func(g model.Feature) bool { return g.ID == other })
			if ok && other != fid && (hasStr(f.Conflicts, other) || hasStr(g.Conflicts, fid)) {
				return fmt.Errorf("VM %s : les fonctionnalités %q et %q sont incompatibles : gardez-en une seule", v.Name, f.Name, g.Name)
			}
		}
		if !KindAllowed(f, v.Tmpl) {
			return fmt.Errorf("VM %s : la fonctionnalité %q est réservée aux serveurs (%s est un poste client)", v.Name, f.Name, v.Tmpl.Name)
		}
		if v.IP == "" && v.Tmpl.Role != "router" && !f.AnyNetwork && !f.Auto {
			if v.Req.DHCP {
				return fmt.Errorf("VM %s : la fonctionnalité %q demande une IP statique (décochez « DHCP »)", v.Name, f.Name)
			}
			return fmt.Errorf("VM %s : la fonctionnalité %q demande une IP statique (placez la VM derrière pfSense)", v.Name, f.Name)
		}
		params := map[string]string{}
		for _, p := range f.Params {
			params[p.Key] = p.Default
			if x, ok := v.Req.Params[f.ID+"."+p.Key]; ok && x != "" {
				params[p.Key] = x
			}
		}
		// Jonction au domaine : le mot de passe par défaut est celui de l'administrateur du contrôleur (modèle Windows
		// serveur), pas celui du compte de la VM elle-même (student sous Debian).
		if f.ID == "ad-join" && params["password"] == "" {
			if dc, ok := find(cat.Templates, func(t model.Template) bool { return t.OS == "windows" && t.Kind == "server" }); ok {
				params["password"] = first(cat.Account.Password, dc.Password) // mot de passe donné à l'Administrateur du contrôleur
			}
		}
		// Nouveau domaine : Windows refuse de créer le domaine si son nom NetBIOS est celui de la machine
		// (VM « DomaineA » + domaine « domaineA.local » → NetBIOS DOMAINEA). La VM était créée mais restait en
		// WORKGROUP, sans message pour l'utilisateur : on le signale avant la création.
		if f.ID == "ad-ds" {
			nb := strings.TrimSpace(params["netbios"])
			if nb == "" {
				nb = strings.Split(strings.TrimSpace(params["domain"]), ".")[0]
			}
			if strings.EqualFold(trunc15(nb), trunc15(v.Name)) {
				return fmt.Errorf("VM %s : le nom NetBIOS du domaine (%s) ne peut pas être le nom de la machine, Windows refuserait de créer le domaine : renommez la VM ou choisissez un autre nom de domaine (ou de NetBIOS)", v.Name, strings.ToUpper(trunc15(nb)))
			}
		}
		cfg.Features = append(cfg.Features, featCfg{ID: f.ID, Params: params})
		if script == "" { // fonctionnalité gérée directement par le lanceur (ex. strict-dmz)
			continue
		}
		body, err := fetch(script)
		if err != nil {
			return fmt.Errorf("script %s : %w", script, err)
		}
		ext := map[string]string{"linux": "sh", "windows": "ps1", "freebsd": "sh"}[v.Tmpl.OS]
		if ext == "ps1" && !bytes.HasPrefix(body, utf8BOM) {
			// Windows PowerShell 5.1 lit un .ps1 sans BOM comme du texte ANSI : les accents des messages des
			// fonctionnalités arrivaient déformés dans lab-init.log (« supplÃ©mentaire »)
			body = append(append([]byte{}, utf8BOM...), body...)
		}
		v.ConfigFiles["feature-"+f.ID+"."+ext] = body
	}

	js, _ := json.MarshalIndent(cfg, "", "  ")
	v.ConfigFiles["lab.json"] = js
	env := renderEnv(cfg)
	if v.Tmpl.OS == "linux" {
		env += lightdmEarly
	}
	v.ConfigFiles["lab.env"] = []byte(env)
	if v.Tmpl.Role == "router" {
		ovr, err := dnsOverrides(cat, lab)
		if err != nil {
			return err
		}
		x, err := PfSenseConfig(lab, v, cfg.Features, ovr, cat.Network.PfSenseDNS, pass)
		if err != nil {
			return err
		}
		v.ConfigFiles["config.xml"] = x
	}
	return nil
}

// KindAllowed : la fonctionnalité convient-elle à ce genre de machine ? (un poste client ne fait pas serveur DHCP)
func KindAllowed(f model.Feature, t model.Template) bool {
	if len(f.Kinds) == 0 || t.Kind == "" {
		return true
	}
	for _, k := range f.Kinds {
		if k == t.Kind {
			return true
		}
	}
	return false
}

// comptes système qu'on ne laisse pas choisir comme compte de connexion
var reservedUsers = map[string]bool{"root": true, "daemon": true, "bin": true, "sys": true, "sync": true, "games": true,
	"man": true, "lp": true, "mail": true, "news": true, "uucp": true, "proxy": true, "www-data": true, "backup": true,
	"list": true, "irc": true, "nobody": true, "systemd-network": true, "systemd-timesync": true, "messagebus": true,
	"sshd": true, "_apt": true, "lightdm": true, "admin": true, "sudo": true, "users": true, "adm": true}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// lightdmEarly : fin de lab.env des VM Linux, pour l'écran de connexion de Debian GUI (demande du 15/12).
// L'agent des VM (lab-init.sh, dans l'image) lit lab.env par « . lab.env » dès le début du démarrage, AVANT l'écran
// de connexion : ces lignes y retirent l'ouverture de session automatique des images fabriquées avant le 15/12 et
// présélectionnent le compte de connexion (sinon l'écran s'ouvre sur « Autre… »). Sans cela, il faudrait refaire
// l'image, ou relancer l'écran de connexion plus tard, ce qui fermait la session déjà ouverte.
// Règles : lab.env est relu plusieurs fois (aussi avec « set -e ») : chaque ligne doit être sans effet la 2e fois et
// ne jamais échouer ; la dernière commande doit réussir (« : »), sinon l'agent croit lab.env illisible. Le compte
// n'est présélectionné que si l'écran n'en mémorise aucun, ou celui du modèle (renommé juste après par l'agent).
// Sans objet sur Debian CLI et AlmaLinux (pas de lightdm). Peut être retiré quand l'image Debian GUI aura été refaite.
const lightdmEarly = `# Écran de connexion (Debian GUI) : pas de session automatique, compte présélectionné
if [ -f /etc/lightdm/lightdm.conf.d/50-lab-autologin.conf ]; then rm -f /etc/lightdm/lightdm.conf.d/50-lab-autologin.conf; printf '[Seat:*]\ngreeter-hide-users=false\n' > /etc/lightdm/lightdm.conf.d/50-lab-greeter.conf 2>/dev/null || :; fi
_vmf_u=$(sed -n 's/^last-user=//p' /var/lib/lightdm/.cache/lightdm-gtk-greeter/state 2>/dev/null || :)
if [ -d /etc/lightdm ] && [ -n "$LAB_LOGIN_USER" ] && { [ -z "$_vmf_u" ] || [ "$_vmf_u" = "$LAB_USER" ]; }; then mkdir -p /var/lib/lightdm/.cache/lightdm-gtk-greeter 2>/dev/null && printf '[greeter]\nlast-user=%s\n' "$LAB_LOGIN_USER" > /var/lib/lightdm/.cache/lightdm-gtk-greeter/state 2>/dev/null && chown -R lightdm:lightdm /var/lib/lightdm/.cache 2>/dev/null || :; fi
unset _vmf_u
:
`

// renderEnv écrit lab.env pour les agents shell (Linux, pfSense) : pas besoin de jq.
func renderEnv(c agentCfg) string {
	var b strings.Builder
	w := func(k, v string) { fmt.Fprintf(&b, "%s=%s\n", k, shq(v)) }
	w("LAB_INSTANCE_ID", c.InstanceID)
	w("LAB_NAME", c.Lab)
	w("LAB_HOSTNAME", c.Hostname)
	w("LAB_ROLE", c.Role)
	w("LAB_USER", c.User)
	w("LAB_LOGIN_USER", c.LoginUser)
	w("LAB_ADMIN_PASSWORD", c.AdminPassword)
	w("LAB_NET_MODE", c.Network.Mode)
	w("LAB_IP", c.Network.IP)
	w("LAB_PREFIX", fmt.Sprint(c.Network.Prefix))
	w("LAB_GATEWAY", c.Network.Gateway)
	w("LAB_DNS", strings.Join(c.Network.DNS, " "))
	var subs []string // réseaux derrière pfSense : « nom=cidr=passerelle » séparés par des espaces
	for _, s := range c.Subnets {
		subs = append(subs, s.Name+"="+s.CIDR+"="+s.Gateway)
	}
	w("LAB_SUBNETS", strings.Join(subs, " "))
	var ids []string
	for _, f := range c.Features {
		ids = append(ids, f.ID)
		keys := make([]string, 0, len(f.Params))
		for k := range f.Params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			w("LAB_F_"+envKey(f.ID)+"_"+envKey(k), f.Params[k])
		}
	}
	w("LAB_FEATURES", strings.Join(ids, " "))
	return b.String()
}

func envKey(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, s))
}

var reZone = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

// dnsOverrides : pour chaque VM qui reçoit la fonctionnalité « dns-server », pfSense redirige la zone de cette VM
// vers elle. Ainsi toutes les VM du laboratoire (qui interrogent pfSense) résolvent les noms de la zone.
func dnsOverrides(cat model.Catalog, lab *Lab) ([]pfOverride, error) {
	def := "labo.internal"
	if f, ok := find(cat.Features, func(f model.Feature) bool { return f.ID == "dns-server" }); ok {
		for _, p := range f.Params {
			if p.Key == "zone" && p.Default != "" {
				def = p.Default
			}
		}
	}
	var out []pfOverride
	seen := map[string]string{}
	for _, v := range lab.VMs {
		if v.IP == "" {
			continue
		}
		has := false
		for _, id := range v.Req.Features {
			if id == "dns-server" {
				has = true
			}
		}
		if !has {
			continue
		}
		zone := def
		if z := strings.TrimSpace(v.Req.Params["dns-server.zone"]); z != "" {
			zone = z
		}
		zone = strings.ToLower(strings.TrimSuffix(zone, "."))
		if !reZone.MatchString(zone) {
			return nil, fmt.Errorf("VM %s : nom de zone DNS invalide %q", v.Name, zone)
		}
		if other, dup := seen[zone]; dup {
			return nil, fmt.Errorf("la zone DNS %q est demandée par deux VM (%s et %s)", zone, other, v.Name)
		}
		seen[zone] = v.Name
		out = append(out, pfOverride{Domain: zone, IP: v.IP})
	}
	return out, nil
}
