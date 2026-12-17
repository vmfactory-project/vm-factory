package pve

// Jeton UNIQUE et niveaux de droits choisis par l'utilisateur (étape 2d.9).
//
// L'utilisateur choisit, comme pour un partage de dossier sous Windows, le niveau le plus haut qu'il accorde ; les
// niveaux inférieurs sont compris :
//
//	audit      lecture seule de tout le serveur (tableau de bord, audit)                 obligatoire
//	vmfactory  + créer, gérer, sauvegarder et mettre à jour les VM de VM Factory (pool)
//	toutes     + les mêmes droits sur TOUTES les VM et tous les stockages du serveur
//	root       + droits complets sur tout Proxmox (rôle Administrator)
//
// Un jeton ne peut pas augmenter ses propres droits : ils sont posés avec un compte administrateur de Proxmox
// (root@pam), soit par la page (mot de passe saisi une fois, jamais enregistré), soit par le script
// tools/proxmox/preparer-vmfactory.sh --niveau=… (méthode manuelle). Les deux appliquent le même plan (aclPlan).
// Ce que le jeton peut faire est ensuite LU auprès de Proxmox (/access/permissions) : Proxmox fait foi.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Levels : niveaux, du plus bas au plus haut.
var Levels = []string{"audit", "vmfactory", "toutes", "root"}

// LevelIndex : rang d'un niveau (-1 s'il est inconnu).
func LevelIndex(l string) int {
	for i, x := range Levels {
		if x == l {
			return i
		}
	}
	return -1
}

// Compte et jeton uniques de VM Factory sur chaque Proxmox.
const (
	ServiceUser  = "vmfactory@pve"
	ServiceToken = "serveur"
	RoleVMs      = "VMFactory"
	RoleISO      = "VMFactoryISO"
)

// VMPrivs : droits du rôle VMFactory (posé sur le pool au niveau « vmfactory », sur /vms au niveau « toutes »).
// Lancer une commande dans une VM (mise à jour) = VM.GuestAgent.Unrestricted = root DANS ces VM.
var VMPrivs = []string{"VM.Allocate", "VM.Clone", "VM.Audit", "VM.PowerMgmt", "VM.Console", "VM.Config.CDROM",
	"VM.Config.CPU", "VM.Config.Memory", "VM.Config.Disk", "VM.Config.Network", "VM.Config.Options", "VM.Config.HWType",
	"VM.GuestAgent.Audit", "VM.GuestAgent.FileRead", "VM.GuestAgent.Unrestricted", "VM.Snapshot", "VM.Backup",
	"Datastore.Audit", "Datastore.AllocateSpace", "Datastore.AllocateTemplate", "SDN.Use", "Sys.Audit", "Pool.Audit",
	"Pool.Allocate"}

// ACL : un rôle donné au compte de VM Factory sur un chemin.
type ACL struct{ Path, Role string }

// ACLPlan : droits à poser pour un niveau (cumulés). Même plan que le script --niveau.
func ACLPlan(level, pool, vmStore, isoStore string) []ACL {
	n := LevelIndex(level)
	p := []ACL{{"/", "PVEAuditor"}}
	if n >= 1 {
		p = append(p, ACL{"/pool/" + pool, RoleVMs}, ACL{"/storage/" + vmStore, RoleVMs},
			ACL{"/storage/" + isoStore, RoleVMs}, ACL{"/storage/" + isoStore, RoleISO}, ACL{"/sdn/zones/localnetwork", RoleVMs})
	}
	if n >= 2 {
		p = append(p, ACL{"/vms", RoleVMs}, ACL{"/storage", RoleVMs}, ACL{"/sdn/zones", RoleVMs})
	}
	if n >= 3 {
		p = append(p, ACL{"/", "Administrator"})
	}
	return p
}

// AccountFor : compte de VM Factory pour un nœud. Un Proxmox seul : vmfactory@pve. Dans un cluster, les comptes
// et leurs droits sont communs à tous les nœuds : chaque nœud reçoit donc SON compte (vmfactory-<nœud>@pve), avec
// son jeton et ses propres droits. Chaque nœud s'administre ainsi à part (ex. audit seul sur un nœud de production).
func AccountFor(node string, clustered bool) string {
	if !clustered || node == "" {
		return ServiceUser
	}
	n := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '-'
	}, node)
	return "vmfactory-" + n + "@pve"
}

// IsServiceUser : compte créé par VM Factory (vmfactory@pve ou vmfactory-<nœud>@pve) ?
func IsServiceUser(user string) bool {
	return user == ServiceUser || (strings.HasPrefix(user, "vmfactory-") && strings.HasSuffix(user, "@pve") && len(user) > len("vmfactory-@pve"))
}

// ClusterName : nom du cluster Proxmox, "" pour un nœud seul (ou si la lecture est refusée).
func (c *Client) ClusterName() string {
	data, err := c.call(http.MethodGet, "/cluster/status", nil)
	if err != nil {
		return ""
	}
	var st []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal(data, &st)
	for _, e := range st {
		if e.Type == "cluster" {
			return e.Name
		}
	}
	return ""
}

// TokenWorks : ce jeton est-il accepté par ce serveur (adresse et empreinte données) ? Dans un cluster, le jeton
// d'un nœud est accepté par tous les autres : c'est ainsi que VM Factory reconnaît deux nœuds d'un même cluster.
func TokenWorks(rawURL, fingerprint, tokenID, secret string) bool {
	_, err := New(Config{URL: strings.TrimRight(rawURL, "/"), Fingerprint: fingerprint, TokenID: tokenID, TokenSecret: secret}).Version()
	return err == nil
}

// Rights : ce que le jeton peut faire, lu auprès de Proxmox.
type Rights struct {
	Level        string `json:"niveau"`            // plus haut niveau complet ("" : droits personnalisés ou anciens)
	Audit        bool   `json:"audit"`             // lire tout le serveur (cases de l'audit)
	VMs          bool   `json:"vms"`               // créer et gérer les VM de VM Factory
	Update       bool   `json:"maj"`               // lancer une commande dans les VM de VM Factory
	BackupPool   bool   `json:"sauvegarde_pool"`   // sauvegarder les VM de VM Factory
	BackupAll    bool   `json:"sauvegarde_toutes"` // sauvegarder n'importe quelle VM
	AllVMs       bool   `json:"toutes"`            // droits sur toutes les VM
	Root         bool   `json:"root"`              // droits complets
	Unverifiable bool   `json:"invérifiable,omitempty"`
	ReadOnly     bool   `json:"lecture_seule,omitempty"` // lecture seule réglée dans la page : rien n'est créé ni modifié
	// Droits action par action sur le pool (lus dans la même réponse de Proxmox : aucune requête de plus). Ils
	// servent aux jetons « personnalisés » (ex. compte personnel sur un Proxmox qu'on n'administre pas).
	Power     bool `json:"marche"`      // démarrer, arrêter (VM.PowerMgmt)
	Delete    bool `json:"suppression"` // supprimer (VM.Allocate)
	ISOUpload bool `json:"envoi_iso"`   // envoyer un CD sur le stockage des ISO (Datastore.AllocateTemplate)
	// AgentWrite : écrire un fichier dans les VM par l'agent invité (VM.GuestAgent.FileWrite, ou Unrestricted qui
	// le comprend) : remplace le CD de réglages quand l'envoi d'ISO est refusé.
	AgentWrite bool `json:"ecriture_agent"`
	Create     bool `json:"creation"`          // créer une VM : cloner + disque + réglages (CD, ou agent invité)
	Snapshot   bool `json:"instantanes"`       // créer et supprimer les instantanés (VM.Snapshot)
	Rollback   bool `json:"retour_instantane"` // revenir à un instantané (VM.Snapshot.Rollback, ou VM.Snapshot)
}

// Permissions : droits effectifs du jeton, par chemin (GET /access/permissions).
func (c *Client) Permissions() (map[string]map[string]int, error) {
	data, err := c.call(http.MethodGet, "/access/permissions", nil)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]int{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// has : le droit est-il accordé sur ce chemin ou sur l'un de ses parents ? Dans la réponse de Proxmox, la valeur
// n'est pas « oui/non » : 1 = le droit se propage aux chemins du dessous, 0 = il vaut pour ce chemin seulement.
// Sur le chemin demandé, les deux comptent ; sur un parent, seul un droit propagé (1) compte.
func has(perms map[string]map[string]int, path, priv string) bool {
	exact := true
	for {
		if v, ok := perms[path][priv]; ok && (exact || v == 1) {
			return true
		}
		exact = false
		if path == "/" || path == "" {
			return false
		}
		i := strings.LastIndex(path, "/")
		if i <= 0 {
			path = "/"
		} else {
			path = path[:i]
		}
	}
}

// ComputeRights : traduit les droits effectifs en fonctions de VM Factory.
func ComputeRights(perms map[string]map[string]int, pool, vmStore, isoStore string) Rights {
	pp := "/pool/" + pool
	any := func(priv string, paths ...string) bool {
		for _, p := range paths {
			if has(perms, p, priv) {
				return true
			}
		}
		return false
	}
	r := Rights{
		Audit:      has(perms, "/", "Sys.Audit") && has(perms, "/access", "Sys.Audit"),
		VMs:        any("VM.Clone", pp, "/vms") && any("VM.Allocate", pp, "/vms") && any("VM.PowerMgmt", pp, "/vms"),
		Update:     any("VM.GuestAgent.Unrestricted", pp, "/vms") && any("VM.Snapshot", pp, "/vms"),
		BackupPool: any("VM.Backup", pp, "/vms"),
		BackupAll:  has(perms, "/vms", "VM.Backup"),
		AllVMs:     has(perms, "/vms", "VM.Allocate") && has(perms, "/vms", "VM.GuestAgent.Unrestricted"),
		Root:       has(perms, "/", "Permissions.Modify") && has(perms, "/", "Sys.Modify"),
		Power:      any("VM.PowerMgmt", pp, "/vms"),
		Delete:     any("VM.Allocate", pp, "/vms"),
		ISOUpload:  isoStore != "" && has(perms, "/storage/"+isoStore, "Datastore.AllocateTemplate"),
	}
	r.Snapshot = any("VM.Snapshot", pp, "/vms")
	r.Rollback = r.Snapshot || any("VM.Snapshot.Rollback", pp, "/vms")
	r.AgentWrite = (any("VM.GuestAgent.FileWrite", pp, "/vms") || any("VM.GuestAgent.Unrestricted", pp, "/vms")) && r.Power
	r.Create = (r.ISOUpload || r.AgentWrite) && any("VM.Clone", pp, "/vms") && any("VM.Allocate", pp, "/vms") &&
		(vmStore == "" || has(perms, "/storage/"+vmStore, "Datastore.AllocateSpace"))
	switch {
	case r.Audit && r.Root:
		r.Level = "root"
	case r.Audit && r.AllVMs && r.VMs && r.Update:
		r.Level = "toutes"
	case r.Audit && r.VMs && r.Update && r.BackupPool:
		r.Level = "vmfactory"
	case r.Audit:
		r.Level = "audit"
	}
	return r
}

// --- Connexion avec un compte administrateur (méthode A) ---

// ErrNeedTFA : le compte a une double authentification : il faut le code.
var ErrNeedTFA = errors.New("ce compte a une double authentification : indiquez le code à 6 chiffres de votre application")

// AdminLogin ouvre une session Proxmox avec un compte administrateur (ex. root@pam) et son mot de passe, sur un
// serveur dont l'empreinte du certificat est déjà confirmée. Le mot de passe sert à cette seule connexion : il
// n'est ni gardé ni écrit. La session (ticket) ne vit que le temps de l'opération demandée.
func AdminLogin(rawURL, fingerprint, user, password, otp string) (*Client, error) {
	if user == "" {
		user = "root@pam"
	}
	if !strings.Contains(user, "@") {
		user += "@pam"
	}
	c := New(Config{URL: strings.TrimRight(rawURL, "/"), Fingerprint: fingerprint})
	type ticket struct {
		Ticket  string      `json:"ticket"`
		CSRF    string      `json:"CSRFPreventionToken"`
		NeedTFA interface{} `json:"NeedTFA"`
	}
	data, err := c.call(http.MethodPost, "/access/ticket", url.Values{"username": {user}, "password": {password}})
	if err != nil {
		if ae, ok := err.(*APIError); ok && ae.Status == http.StatusUnauthorized {
			return nil, errors.New("connexion refusée : compte ou mot de passe incorrect")
		}
		return nil, err
	}
	var t ticket
	if err := json.Unmarshal(data, &t); err != nil || t.Ticket == "" {
		return nil, errors.New("réponse de connexion illisible")
	}
	if t.NeedTFA != nil && fmt.Sprint(t.NeedTFA) != "0" && fmt.Sprint(t.NeedTFA) != "false" {
		if strings.TrimSpace(otp) == "" {
			return nil, ErrNeedTFA
		}
		data, err = c.call(http.MethodPost, "/access/ticket", url.Values{"username": {user},
			"password": {"totp:" + strings.TrimSpace(otp)}, "tfa-challenge": {t.Ticket}})
		if err != nil {
			return nil, errors.New("code de double authentification refusé")
		}
		t = ticket{}
		if err := json.Unmarshal(data, &t); err != nil || t.Ticket == "" {
			return nil, errors.New("réponse de connexion illisible")
		}
	}
	c.ticket, c.csrf = t.Ticket, t.CSRF
	return c, nil
}

// PrepareOptions : ce qu'il faut créer sur le Proxmox.
type PrepareOptions struct {
	Level, Pool, VMStorage, ISOStorage string
	NewToken                           bool   // (re)créer le jeton et renvoyer son secret (ajout d'un serveur)
	User                               string // compte de VM Factory (AccountFor) ; vide : ServiceUser
}

// Prepare crée (ou complète) le pool, les rôles et le compte de VM Factory, remplace ses droits par ceux du niveau
// choisi et, si demandé, (re)crée son jeton. Réservé à une session administrateur (AdminLogin). Renvoie le secret.
func (c *Client) Prepare(o PrepareOptions) (tokenID, secret string, err error) {
	if c.ticket == "" {
		return "", "", errors.New("session administrateur requise")
	}
	if LevelIndex(o.Level) < 0 {
		return "", "", fmt.Errorf("niveau de droits inconnu : %q", o.Level)
	}
	user := o.User
	if user == "" {
		user = ServiceUser
	}
	if !IsServiceUser(user) {
		return "", "", fmt.Errorf("compte %q : ce n'est pas un compte de VM Factory", user)
	}
	if LevelIndex(o.Level) >= 1 && (o.VMStorage == "" || o.ISOStorage == "") {
		return "", "", errors.New("stockages des VM et des ISO à choisir")
	}
	exists := func(path string) bool { _, err := c.call(http.MethodGet, path, nil); return err == nil }
	// Pool (même au niveau audit : vide, il ne gêne pas et prépare une montée de niveau)
	if !exists("/pools/" + url.PathEscape(o.Pool)) {
		if _, err := c.call(http.MethodPost, "/pools", url.Values{"poolid": {o.Pool}, "comment": {"VM de VM Factory"}}); err != nil {
			return "", "", err
		}
	}
	// Rôles
	for role, privs := range map[string][]string{RoleVMs: VMPrivs, RoleISO: {"Datastore.Allocate"}} {
		v := url.Values{"privs": {strings.Join(privs, ",")}}
		if exists("/access/roles/" + role) {
			_, err = c.call(http.MethodPut, "/access/roles/"+role, v)
		} else {
			v.Set("roleid", role)
			_, err = c.call(http.MethodPost, "/access/roles", v)
		}
		if err != nil {
			return "", "", err
		}
	}
	// Compte
	if !exists("/access/users/" + url.PathEscape(user)) {
		if _, err := c.call(http.MethodPost, "/access/users", url.Values{"userid": {user}, "comment": {"VM Factory"}}); err != nil {
			return "", "", err
		}
	}
	// Droits : on retire tous ceux du compte, puis on pose ceux du niveau
	if err := c.setACL(user, ACLPlan(o.Level, o.Pool, o.VMStorage, o.ISOStorage)); err != nil {
		return "", "", err
	}
	tokenID = user + "!" + ServiceToken
	if !o.NewToken {
		return tokenID, "", nil
	}
	tpath := "/access/users/" + url.PathEscape(user) + "/token/" + ServiceToken
	if exists(tpath) {
		if _, err := c.call(http.MethodDelete, tpath, nil); err != nil {
			return "", "", err
		}
	}
	data, err := c.call(http.MethodPost, tpath, url.Values{"privsep": {"0"}, "comment": {"VM Factory"}})
	if err != nil {
		return "", "", err
	}
	var tok struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(data, &tok); err != nil || tok.Value == "" {
		return "", "", errors.New("jeton créé, mais secret illisible")
	}
	return tokenID, tok.Value, nil
}

// setACL remplace les droits du compte de VM Factory (user) par le plan donné. Les droits des autres comptes,
// y compris ceux de VM Factory pour les autres nœuds d'un cluster, ne sont pas touchés.
func (c *Client) setACL(user string, plan []ACL) error {
	data, err := c.call(http.MethodGet, "/access/acl", nil)
	if err != nil {
		return err
	}
	var cur []struct {
		Path string `json:"path"`
		Type string `json:"type"`
		UGID string `json:"ugid"`
		Role string `json:"roleid"`
	}
	_ = json.Unmarshal(data, &cur)
	want := map[ACL]bool{}
	for _, a := range plan {
		want[a] = true
	}
	for _, a := range cur {
		if a.Type == "user" && a.UGID == user && !want[ACL{a.Path, a.Role}] {
			if _, err := c.call(http.MethodPut, "/access/acl", url.Values{"path": {a.Path}, "users": {user},
				"roles": {a.Role}, "delete": {"1"}}); err != nil {
				return err
			}
		}
	}
	paths := make([]ACL, 0, len(plan))
	paths = append(paths, plan...)
	sort.Slice(paths, func(i, j int) bool { return paths[i].Path < paths[j].Path })
	for _, a := range paths {
		if _, err := c.call(http.MethodPut, "/access/acl", url.Values{"path": {a.Path}, "users": {user},
			"roles": {a.Role}, "propagate": {"1"}}); err != nil {
			return err
		}
	}
	return nil
}
