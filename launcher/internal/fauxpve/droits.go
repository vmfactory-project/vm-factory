package fauxpve

// Comptes, rôles, droits et connexion administrateur du faux Proxmox (étape 2d.9).
//
// Le jeton principal a les droits que lui donnent les ACL du compte vmfactory@pve, calculés comme sur un vrai
// Proxmox (rôle × chemin, propagés aux sous-chemins et, pour /pool/<pool>, aux VM du pool). Au départ : le
// niveau « vmfactory ». Le compte root@pam (mot de passe d'exemple P@ssw0rd) peut tout faire et préparer le
// serveur comme la page (méthode A) le demande.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vmfactory/launcher/internal/pve"
)

// Mot de passe root et code de double authentification acceptés par le faux Proxmox (exemples).
const (
	RootPassword = "P@ssw0rd"
	TFACode      = "123456"
)

// aclEntry : un rôle sur un chemin ; noprop : droit NON propagé (case « Propager » décochée dans Proxmox), comme
// les droits d'un compte personnel sur un Proxmox qu'on n'administre pas.
type aclEntry struct {
	path, ugid, role string
	noprop           bool
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// initAccess : rôles intégrés, rôles de VM Factory et droits de départ (niveau « vmfactory »).
func (f *Fake) initAccess() {
	all := map[string]bool{}
	for _, p := range append(pve.VMPrivs, "Permissions.Modify", "Sys.Modify", "Sys.Console", "User.Modify",
		"Datastore.Allocate", "Realm.Allocate", "SDN.Allocate", "VM.Migrate", "VM.Replicate") {
		all[p] = true
	}
	f.roles = map[string]map[string]bool{
		"PVEAuditor":    set("Sys.Audit", "VM.Audit", "Datastore.Audit", "Pool.Audit", "SDN.Audit", "VM.GuestAgent.Audit", "Mapping.Audit"),
		"Administrator": all,
		pve.RoleVMs:     set(pve.VMPrivs...),
		pve.RoleISO:     set("Datastore.Allocate"),
		// niveau « perso » : compte personnel sur un Proxmox qu'on n'administre pas (droits sur son pool, pas de
		// lecture du serveur, pas d'envoi d'ISO)
		"PersoVM":       set("VM.Allocate", "VM.Clone", "VM.Audit", "VM.PowerMgmt", "VM.Console", "VM.Config.CDROM", "VM.Config.CPU", "VM.Config.Memory", "VM.Config.Disk", "VM.Config.Network", "VM.Config.Options", "VM.Config.HWType", "VM.Config.Cloudinit", "VM.GuestAgent.Audit", "VM.GuestAgent.FileRead", "VM.GuestAgent.FileWrite", "VM.GuestAgent.Unrestricted", "VM.Snapshot", "VM.Backup", "Pool.Audit", "Pool.Allocate"),
		"PersoStockage": set("Datastore.AllocateSpace"),
	}
	f.users = map[string]bool{"root@pam": true, pve.ServiceUser: true}
	f.tokens = map[string]string{} // en-tête accepté -> identifiant du jeton (jetons créés par la préparation)
	f.SetLevel("vmfactory")
}

func set(privs ...string) map[string]bool {
	m := map[string]bool{}
	for _, p := range privs {
		m[p] = true
	}
	return m
}

// SetLevel : remplace les droits du compte vmfactory@pve par ceux d'un niveau (tests, démonstration).
func (f *Fake) SetLevel(level string) {
	var keep []aclEntry
	for _, a := range f.acl {
		if a.ugid != pve.ServiceUser {
			keep = append(keep, a)
		}
	}
	if level == "perso" {
		for _, a := range []aclEntry{{"/pool/vmfactory", pve.ServiceUser, "PersoVM", true}, {"/storage/local-lvm", pve.ServiceUser, "PersoStockage", true},
			{"/storage/local", pve.ServiceUser, "PersoStockage", true}, {"/sdn/zones/localnetwork", pve.ServiceUser, "PersoStockage", true}} {
			keep = append(keep, a)
		}
	}
	if pve.LevelIndex(level) >= 0 { // niveau inconnu (ex. « aucun ») : plus aucun droit
		for _, a := range pve.ACLPlan(level, "vmfactory", "local-lvm", "local") {
			keep = append(keep, aclEntry{a.Path, pve.ServiceUser, a.Role, false})
		}
	}
	f.acl = keep
}

// perms : droits effectifs du compte, par chemin, comme /access/permissions (chemins des ACL + VM du pool).
func (f *Fake) perms(user string) map[string]map[string]int {
	out := map[string]map[string]int{}
	add := func(path string, role string, noprop bool) {
		if out[path] == nil {
			out[path] = map[string]int{}
		}
		for p := range f.roles[role] {
			if noprop && out[path][p] != 1 {
				out[path][p] = 0 // accordé sur ce chemin seulement (Proxmox renvoie 0)
			} else {
				out[path][p] = 1
			}
		}
	}
	for _, a := range f.acl {
		if a.ugid == user {
			add(a.path, a.role, a.noprop)
		}
	}
	// Proxmox propage /pool/<pool> aux membres du pool : /vms/<id>
	for _, a := range f.acl {
		if a.ugid == user && strings.HasPrefix(a.path, "/pool/") {
			for _, v := range f.vms {
				if v.Pool == strings.TrimPrefix(a.path, "/pool/") {
					add("/vms/"+strconv.Itoa(v.VMID), a.role, a.noprop)
				}
			}
		}
	}
	return out
}

// can : le compte a-t-il ce droit sur cette VM ?
func (f *Fake) can(user, priv string, vmid int) bool {
	return f.canPath(user, "/vms/"+strconv.Itoa(vmid), priv)
}

// canPath : comme Proxmox, un droit vaut sur son chemin (0 ou 1) et sur les chemins du dessous s'il est propagé (1).
func (f *Fake) canPath(user, path, priv string) bool {
	p := f.perms(user)
	for exact := true; ; exact = false {
		if v, ok := p[path][priv]; ok && (exact || v == 1) {
			return true
		}
		if path == "/" {
			return false
		}
		if i := strings.LastIndex(path, "/"); i > 0 {
			path = path[:i]
		} else {
			path = "/"
		}
	}
}

// who : qui appelle ? « main », « audit », « maj », « admin » ou « » (refusé).
func (f *Fake) who(r *http.Request) string {
	a := r.Header.Get("Authorization")
	switch {
	case a != "" && a == f.auth:
		return "main"
	case a != "" && f.tokens[a] != "":
		return "main"
	case f.auditAuth != "" && a == f.auditAuth:
		return "audit"
	case f.majAuth != "" && a == f.majAuth:
		return "maj"
	}
	if c, err := r.Cookie("PVEAuthCookie"); err == nil && f.ticket != "" && c.Value == f.ticket {
		if r.Method != http.MethodGet && r.Header.Get("CSRFPreventionToken") != f.csrf {
			return ""
		}
		return "admin"
	}
	return ""
}

// caller : compte Proxmox du jeton qui appelle (vmfactory@pve pour le jeton de départ).
func (f *Fake) caller(r *http.Request) string {
	id := f.tokens[r.Header.Get("Authorization")]
	if id == "" {
		id = f.user
	}
	u, _, _ := strings.Cut(id, "!")
	return u
}

// guard : contrôle des droits du jeton principal sur les actions qui modifient une VM (comme Proxmox).
func (f *Fake) guard(w http.ResponseWriter, r *http.Request, p string, parts []string) bool {
	need, vmid := "", 0
	if len(parts) >= 4 && parts[2] == "qemu" {
		vmid, _ = strconv.Atoi(parts[3])
		what := strings.Join(parts[4:], "/")
		switch {
		case r.Method == http.MethodDelete && what == "":
			need = "VM.Allocate"
		case what == "clone":
			need = "VM.Clone"
		case strings.HasPrefix(what, "status/") && r.Method == http.MethodPost:
			need = "VM.PowerMgmt"
		case what == "sendkey":
			need = "VM.Console"
		case what == "agent/exec" || what == "agent/exec-status":
			need = "VM.GuestAgent.Unrestricted"
		case what == "agent/file-write" && !f.can(f.caller(r), "VM.GuestAgent.Unrestricted", vmid):
			need = "VM.GuestAgent.FileWrite"
		case what == "snapshot" && r.Method == http.MethodPost, strings.HasPrefix(what, "snapshot/") && r.Method == http.MethodDelete:
			need = "VM.Snapshot"
		case strings.HasPrefix(what, "snapshot/") && strings.HasSuffix(what, "/rollback") &&
			!f.can(f.caller(r), "VM.Snapshot", vmid):
			need = "VM.Snapshot.Rollback"
		}
	}
	if p == "/nodes/pve/vzdump" && r.Method == http.MethodPost {
		vmid, _ = strconv.Atoi(r.PostForm.Get("vmid"))
		need = "VM.Backup"
	}
	// Envoi d'un fichier sur un stockage : Datastore.AllocateTemplate sur ce stockage, comme le vrai Proxmox
	if r.Method == http.MethodPost && len(parts) == 5 && parts[0] == "nodes" && parts[2] == "storage" && parts[4] == "upload" &&
		!f.canPath(f.caller(r), "/storage/"+parts[3], "Datastore.AllocateTemplate") {
		fail(w, 403, "Permission check failed (/storage/"+parts[3]+", Datastore.AllocateTemplate)")
		return true
	}
	// Lectures de tout le serveur (audit, état du nœud) : Sys.Audit sur « / », comme le vrai Proxmox
	if r.Method == http.MethodGet && (p == "/nodes/pve/status" || p == "/nodes/pve/apt/update" || p == "/nodes/pve/certificates/info" ||
		p == "/cluster/backup" || strings.HasSuffix(p, "/firewall/options")) && !f.can(f.caller(r), "Sys.Audit", 0) {
		fail(w, 403, "Permission check failed (/, Sys.Audit)")
		return true
	}
	if need == "" || f.can(f.caller(r), need, vmid) {
		return false
	}
	fail(w, 403, fmt.Sprintf("Permission check failed (/vms/%d, %s)", vmid, need))
	return true
}

// access : connexion, droits, comptes, rôles, pools et jetons. Renvoie true si la requête est traitée.
func (f *Fake) access(w http.ResponseWriter, r *http.Request, p, who string) bool {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	switch {
	case p == "/access/ticket" && r.Method == http.MethodPost:
		user, pw := r.PostForm.Get("username"), r.PostForm.Get("password")
		if user != "root@pam" {
			fail(w, 401, "authentication failure")
			return true
		}
		if f.TFA && r.PostForm.Get("tfa-challenge") == "" {
			if pw != RootPassword {
				fail(w, 401, "authentication failure")
				return true
			}
			f.challenge = "PVE:!tfa!" + randHex(8)
			reply(w, map[string]interface{}{"ticket": f.challenge, "CSRFPreventionToken": "x", "NeedTFA": 1})
			return true
		}
		if f.TFA && (r.PostForm.Get("tfa-challenge") != f.challenge || pw != "totp:"+TFACode) {
			fail(w, 401, "authentication failure")
			return true
		}
		if !f.TFA && pw != RootPassword {
			fail(w, 401, "authentication failure")
			return true
		}
		f.ticket, f.csrf = "PVE:root@pam:"+randHex(12), randHex(12)
		f.AdminLogins++
		reply(w, map[string]string{"ticket": f.ticket, "CSRFPreventionToken": f.csrf, "username": "root@pam"})
		return true
	case who == "":
		w.WriteHeader(http.StatusUnauthorized)
		return true
	case p == "/access/permissions":
		if who == "admin" {
			reply(w, map[string]map[string]int{"/": boolMap(f.roles["Administrator"])})
		} else {
			reply(w, f.perms(f.caller(r)))
		}
		return true
	}
	if !strings.HasPrefix(p, "/access/acl") && !strings.HasPrefix(p, "/access/roles") &&
		!(strings.HasPrefix(p, "/access/users") && (r.Method != http.MethodGet || len(parts) > 2)) &&
		!(strings.HasPrefix(p, "/pools") && (r.Method != http.MethodGet || len(parts) > 1)) {
		return false
	}
	if who != "admin" { // gérer les comptes et les droits : jamais avec le jeton
		fail(w, 403, "Permission check failed (/access, Permissions.Modify)")
		return true
	}
	switch {
	case p == "/pools" && r.Method == http.MethodPost:
		f.pools[r.PostForm.Get("poolid")] = true
		reply(w, nil)
	case len(parts) == 2 && parts[0] == "pools":
		if !f.pools[parts[1]] {
			fail(w, 500, "pool '"+parts[1]+"' does not exist")
			return true
		}
		reply(w, map[string]interface{}{"poolid": parts[1]})
	case p == "/access/roles" && r.Method == http.MethodPost:
		f.roles[r.PostForm.Get("roleid")] = set(strings.Split(r.PostForm.Get("privs"), ",")...)
		reply(w, nil)
	case len(parts) == 3 && parts[1] == "roles":
		if f.roles[parts[2]] == nil {
			fail(w, 500, "role '"+parts[2]+"' does not exist")
			return true
		}
		if r.Method == http.MethodPut {
			f.roles[parts[2]] = set(strings.Split(r.PostForm.Get("privs"), ",")...)
		}
		reply(w, boolMap(f.roles[parts[2]]))
	case p == "/access/users" && r.Method == http.MethodPost:
		f.users[r.PostForm.Get("userid")] = true
		reply(w, nil)
	case len(parts) == 3 && parts[1] == "users":
		uid, _ := url.PathUnescape(parts[2])
		if !f.users[uid] {
			fail(w, 500, "no such user ('"+uid+"')")
			return true
		}
		reply(w, map[string]interface{}{"userid": uid})
	case len(parts) == 5 && parts[1] == "users" && parts[3] == "token":
		uid, _ := url.PathUnescape(parts[2])
		id := uid + "!" + parts[4]
		var header string
		for h, t := range f.tokens {
			if t == id {
				header = h
			}
		}
		if strings.HasPrefix(f.auth, "PVEAPIToken="+id+"=") {
			header = f.auth
		}
		switch r.Method {
		case http.MethodGet:
			if header == "" {
				fail(w, 500, "no such token")
				return true
			}
			reply(w, map[string]int{"privsep": 0})
		case http.MethodDelete:
			delete(f.tokens, header)
			if header == f.auth {
				f.auth = ""
			}
			reply(w, nil)
		case http.MethodPost:
			secret := randHex(4) + "-" + randHex(2) + "-" + randHex(2) + "-" + randHex(2) + "-" + randHex(6)
			f.tokens["PVEAPIToken="+id+"="+secret] = id
			reply(w, map[string]interface{}{"full-tokenid": id, "value": secret})
		}
	case p == "/access/acl" && r.Method == http.MethodGet:
		out := []map[string]interface{}{}
		for _, a := range f.acl {
			out = append(out, map[string]interface{}{"path": a.path, "type": "user", "ugid": a.ugid, "roleid": a.role, "propagate": map[bool]int{true: 0, false: 1}[a.noprop]})
		}
		reply(w, out)
	case p == "/access/acl" && r.Method == http.MethodPut:
		e := aclEntry{r.PostForm.Get("path"), r.PostForm.Get("users"), r.PostForm.Get("roles"), r.PostForm.Get("propagate") == "0"}
		var keep []aclEntry
		for _, a := range f.acl {
			if a != e {
				keep = append(keep, a)
			}
		}
		if r.PostForm.Get("delete") != "1" {
			keep = append(keep, e)
		}
		f.acl = keep
		reply(w, nil)
	default:
		fail(w, 501, "non simulé : "+r.Method+" "+p)
	}
	return true
}

func boolMap(m map[string]bool) map[string]int {
	out := map[string]int{}
	for k := range m {
		out[k] = 1
	}
	return out
}

// Grant ajoute un droit au compte vmfactory@pve (tests : rôle sur un autre pool, par exemple « /pool/x », « PersoVM »).
func (f *Fake) Grant(path, role string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acl = append(f.acl, aclEntry{path, pve.ServiceUser, role, false})
}
