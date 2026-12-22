package pve

// Audit d'un nœud Proxmox (étape 2d) : 8 vérifications en lecture seule, avec le jeton d'AUDIT (compte
// vmfactory-audit@pve, rôle PVEAuditor). Chaque vérification donne un niveau et, si besoin, ce qu'il faut faire.
// Une lecture refusée (droit manquant, version de Proxmox plus ancienne) donne le niveau « inconnu », sans
// empêcher les autres vérifications.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Niveaux d'une vérification.
const (
	LevelOK       = "ok"       // rien à faire
	LevelWarn     = "voir"     // à regarder
	LevelCritical = "critique" // à traiter : affiche le « ! » sur le bouton Audit
	LevelUnknown  = "inconnu"  // lecture impossible
)

// Check : une case de l'audit.
type Check struct {
	ID      string     `json:"id"`
	Title   string     `json:"titre"`
	Level   string     `json:"niveau"`
	Summary string     `json:"resume"`
	Details []string   `json:"details"`
	Where   string     `json:"ou"`                  // où agir dans l'interface de Proxmox
	VMs     []AuditVM  `json:"vms,omitempty"`       // VM sans sauvegarde (action « Sauvegarder maintenant »)
	Stores  []string   `json:"stockages,omitempty"` // stockages qui acceptent des sauvegardes
	Updates []AptEntry `json:"-"`
	// Refused : Proxmox a refusé la lecture (droit manquant) ou n'a rien montré à ce compte. Une telle case est
	// retirée de l'audit réduit d'un compte limité (Readable).
	Refused bool `json:"-"`
}

// AuditVM : une VM ou un conteneur sans sauvegarde planifiée.
type AuditVM struct {
	VMID int    `json:"vmid"`
	Name string `json:"nom"`
	Type string `json:"type"` // qemu ou lxc
}

// AptEntry : une mise à jour disponible.
type AptEntry struct {
	Package    string `json:"Package"`
	OldVersion string `json:"OldVersion"`
	Version    string `json:"Version"`
	Origin     string `json:"Origin"`
}

// Report : résultat complet d'un audit.
type Report struct {
	Node     string    `json:"noeud"`
	At       time.Time `json:"le"`
	Checks   []Check   `json:"cases"`
	Critical bool      `json:"critique"`
	// Unreachable : aucune case n'a pu être lue (Proxmox injoignable pendant l'audit). Le rapport est alors refait
	// au bout d'une minute, au lieu d'être gardé jusqu'au prochain audit régulier.
	Unreachable bool `json:"injoignable"`
	// Partial : compte sans le droit de lire tout le serveur (jeton personnel, compte limité) : seules les cases
	// lisibles avec ses droits sont gardées.
	Partial bool `json:"partiel,omitempty"`
}

// Readable : rapport réduit aux cases que le compte a pu lire. Les cases refusées par Proxmox (403, droit
// manquant) sont retirées ; une case illisible pour une autre raison (réseau) reste, pour signaler le problème.
func (r Report) Readable() Report {
	out := r
	out.Partial, out.Critical, out.Checks = true, false, []Check{}
	for _, c := range r.Checks {
		if c.Level == LevelUnknown && c.Refused {
			continue
		}
		if c.Level == LevelCritical {
			out.Critical = true
		}
		out.Checks = append(out.Checks, c)
	}
	return out
}

// failedAll : toutes les cases sont « inconnu ».
func (r Report) failedAll() bool {
	if len(r.Checks) == 0 {
		return false
	}
	for _, c := range r.Checks {
		if c.Level != LevelUnknown {
			return false
		}
	}
	return true
}

// get : lecture d'une adresse de l'API et décodage dans v.
func (c *Client) get(path string, params url.Values, v interface{}) error {
	data, err := c.call(http.MethodGet, path, params)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// unknown : case en niveau « inconnu » avec une explication claire.
func unknown(id, title, where string, err error) Check {
	msg := err.Error()
	refused := false
	if ae, ok := err.(*APIError); ok && ae.Status == 403 || strings.Contains(msg, "403") {
		msg = "lecture refusée par Proxmox (droit manquant au compte d'audit) : " + msg
		refused = true
	}
	return Check{ID: id, Title: title, Level: LevelUnknown, Summary: "Lecture impossible", Details: []string{msg}, Where: where, Refused: refused}
}

// isPVEPackage : paquet de Proxmox lui-même (mise à jour importante).
func isPVEPackage(p string) bool {
	for _, pre := range []string{"pve-", "proxmox-", "qemu-server", "libpve-", "pve-kernel", "proxmox-kernel", "corosync", "zfs"} {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// Audit lance les 8 vérifications en parallèle (now : heure de référence, remplaçable dans les tests).
func (c *Client) Audit(now time.Time) Report {
	node := c.cfg.Node
	base := "/nodes/" + url.PathEscape(node)
	var mu sync.Mutex
	var wg sync.WaitGroup
	checks := map[string]Check{}
	put := func(ch Check) { mu.Lock(); checks[ch.ID] = ch; mu.Unlock() }
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }

	// 1 et 2. Version et mises à jour (une seule lecture de la liste des mises à jour)
	run(func() {
		var ver struct {
			Version string `json:"version"`
			Release string `json:"release"`
		}
		verErr := c.get("/version", nil, &ver)
		var upd []AptEntry
		updErr := c.get(base+"/apt/update", nil, &upd)

		v := Check{ID: "version", Title: "Version de Proxmox", Where: "nœud > Résumé"}
		if verErr != nil {
			v = unknown("version", "Version de Proxmox", "nœud > Résumé", verErr)
		} else {
			v.Level, v.Summary = LevelOK, "Proxmox VE "+ver.Version
			for _, u := range upd {
				if u.Package == "pve-manager" {
					v.Level = LevelWarn
					v.Summary = fmt.Sprintf("Proxmox VE %s : version %s disponible", ver.Version, u.Version)
				}
			}
			if updErr != nil { // version lue, mais impossible de savoir si une plus récente existe : pas « Bon »
				v.Level = LevelUnknown
				v.Details = append(v.Details, "Version disponible inconnue (liste des mises à jour illisible).")
			}
		}
		put(v)

		u := Check{ID: "mises-a-jour", Title: "Mises à jour", Where: "nœud > Mises à jour > « Mettre à jour » (avec votre compte root)"}
		switch {
		case updErr != nil:
			u = unknown(u.ID, u.Title, u.Where, updErr)
			u.Details = append(u.Details, "Selon la version de Proxmox, lire la liste des mises à jour peut exiger le droit "+
				"Sys.Modify, que VM Factory ne demande pas au niveau « Audit ». Consultez la page des mises à jour dans Proxmox.")
		case len(upd) == 0:
			u.Level, u.Summary = LevelOK, "Aucune mise à jour en attente"
			u.Details = []string{"Liste rafraîchie par Proxmox (tâche quotidienne). Pour forcer : nœud > Mises à jour > « Rafraîchir »."}
		default:
			sort.Slice(upd, func(i, j int) bool { return upd[i].Package < upd[j].Package })
			pve := 0
			for _, e := range upd {
				if isPVEPackage(e.Package) {
					pve++
				}
			}
			u.Level = LevelWarn
			u.Summary = fmt.Sprintf("%d mise(s) à jour en attente", len(upd))
			if pve > 0 {
				u.Level = LevelCritical
				u.Summary = fmt.Sprintf("%d mise(s) à jour en attente, dont %d de Proxmox", len(upd), pve)
			}
			for i, e := range upd {
				if i == 12 {
					u.Details = append(u.Details, fmt.Sprintf("… et %d autre(s)", len(upd)-12))
					break
				}
				u.Details = append(u.Details, fmt.Sprintf("%s : %s → %s", e.Package, e.OldVersion, e.Version))
			}
			u.Updates = upd
		}
		put(u)
	})

	// 3. Certificat de l'interface web
	run(func() {
		ch := Check{ID: "certificat", Title: "Certificat HTTPS", Where: "nœud > Système > Certificats"}
		var certs []struct {
			Filename string `json:"filename"`
			NotAfter int64  `json:"notafter"`
			Issuer   string `json:"issuer"`
		}
		if err := c.get(base+"/certificates/info", nil, &certs); err != nil {
			put(unknown(ch.ID, ch.Title, ch.Where, err))
			return
		}
		var cert *struct {
			Filename string `json:"filename"`
			NotAfter int64  `json:"notafter"`
			Issuer   string `json:"issuer"`
		}
		for i := range certs { // le certificat réellement servi : pveproxy-ssl.pem s'il existe, sinon pve-ssl.pem
			if certs[i].Filename == "pveproxy-ssl.pem" || (cert == nil && certs[i].Filename == "pve-ssl.pem") {
				cert = &certs[i]
			}
		}
		if cert == nil || cert.NotAfter == 0 {
			ch.Level, ch.Summary = LevelUnknown, "Certificat introuvable dans la réponse de Proxmox"
			put(ch)
			return
		}
		days := int(time.Unix(cert.NotAfter, 0).Sub(now).Hours() / 24)
		end := time.Unix(cert.NotAfter, 0).Format("02/01/2006")
		switch {
		case days < 0:
			ch.Level, ch.Summary = LevelCritical, "Certificat EXPIRÉ depuis le "+end
		case days < 14:
			ch.Level, ch.Summary = LevelCritical, fmt.Sprintf("Expire dans %d jour(s) (%s)", days, end)
		case days < 45:
			ch.Level, ch.Summary = LevelWarn, fmt.Sprintf("Expire dans %d jours (%s)", days, end)
		default:
			ch.Level, ch.Summary = LevelOK, fmt.Sprintf("Valable jusqu'au %s (%d jours)", end, days)
		}
		ch.Details = []string{"Fichier : " + cert.Filename}
		if days < 45 {
			ch.Details = append(ch.Details, "Certificat autosigné : dans le Shell du nœud, « pvecm updatecerts --force » puis « systemctl restart pveproxy ». "+
				"Certificat Let's Encrypt (ACME) : « Commander le certificat maintenant ». Pensez ensuite à mettre à jour l'empreinte dans VM Factory.")
		}
		put(ch)
	})

	// 4. Sauvegardes : tâches planifiées et résultat des dernières sauvegardes
	run(func() {
		ch := Check{ID: "sauvegardes", Title: "Sauvegardes", Where: "Centre de données > Sauvegarde"}
		var jobs []struct {
			ID       string      `json:"id"`
			Enabled  interface{} `json:"enabled"`
			Schedule string      `json:"schedule"`
			Storage  string      `json:"storage"`
		}
		if err := c.get("/cluster/backup", nil, &jobs); err != nil {
			put(unknown(ch.ID, ch.Title, ch.Where, err))
			return
		}
		active := 0
		for _, j := range jobs {
			if j.Enabled == nil || fmt.Sprint(j.Enabled) == "1" || fmt.Sprint(j.Enabled) == "true" {
				active++
				ch.Details = append(ch.Details, fmt.Sprintf("Tâche planifiée « %s » vers %s", j.Schedule, j.Storage))
			}
		}
		var tasks []struct {
			Status    string `json:"status"`
			StartTime int64  `json:"starttime"`
		}
		_ = c.get(base+"/tasks", url.Values{"typefilter": {"vzdump"}, "limit": {"50"}}, &tasks)
		var lastOK, lastFail int64
		for _, t := range tasks {
			if t.Status == "OK" && t.StartTime > lastOK {
				lastOK = t.StartTime
			}
			if t.Status != "OK" && t.Status != "" && t.StartTime > lastFail {
				lastFail = t.StartTime
			}
		}
		age := func(t int64) string {
			d := now.Sub(time.Unix(t, 0))
			if d < 48*time.Hour {
				return fmt.Sprintf("il y a %d h", int(d.Hours()))
			}
			return fmt.Sprintf("il y a %d jours", int(d.Hours()/24))
		}
		switch {
		case active == 0:
			ch.Level, ch.Summary = LevelCritical, "Aucune sauvegarde planifiée"
			ch.Details = append(ch.Details, "Créez une tâche : Centre de données > Sauvegarde > « Ajouter ».")
		case lastFail > lastOK:
			ch.Level, ch.Summary = LevelCritical, "La dernière sauvegarde a échoué ("+age(lastFail)+")"
		case lastOK == 0:
			ch.Level, ch.Summary = LevelWarn, fmt.Sprintf("%d tâche(s) planifiée(s), aucune sauvegarde réussie visible", active)
		case now.Sub(time.Unix(lastOK, 0)) > 8*24*time.Hour:
			ch.Level, ch.Summary = LevelWarn, "Dernière sauvegarde réussie "+age(lastOK)
		default:
			ch.Level, ch.Summary = LevelOK, fmt.Sprintf("%d tâche(s) planifiée(s), dernière réussie %s", active, age(lastOK))
		}
		put(ch)
	})

	// 5. Stockages : occupation
	run(func() {
		ch := Check{ID: "stockage", Title: "Espace de stockage", Where: "nœud > (stockage) > Résumé"}
		var st []struct {
			Storage string `json:"storage"`
			Type    string `json:"type"`
			Content string `json:"content"`
			Used    int64  `json:"used"`
			Total   int64  `json:"total"`
			Active  int    `json:"active"`
		}
		if err := c.get(base+"/storage", url.Values{"enabled": {"1"}}, &st); err != nil {
			put(unknown(ch.ID, ch.Title, ch.Where, err))
			return
		}
		sort.Slice(st, func(i, j int) bool { return st[i].Storage < st[j].Storage })
		ch.Level = LevelOK
		worst := 0.0
		for _, s := range st {
			if s.Total <= 0 {
				if s.Active == 0 {
					ch.Details = append(ch.Details, s.Storage+" : inactif")
					if ch.Level == LevelOK {
						ch.Level = LevelWarn
					}
				}
				continue
			}
			p := float64(s.Used) * 100 / float64(s.Total)
			ch.Details = append(ch.Details, fmt.Sprintf("%s (%s) : %.0f %% utilisés, %s libres", s.Storage, s.Type, p, humanBytes(s.Total-s.Used)))
			if p > worst {
				worst = p
			}
			if p >= 90 {
				ch.Level = LevelCritical
			} else if p >= 80 && ch.Level == LevelOK {
				ch.Level = LevelWarn
			}
			if strings.Contains(","+s.Content+",", ",backup,") {
				ch.Stores = append(ch.Stores, s.Storage)
			}
		}
		ch.Summary = fmt.Sprintf("Stockage le plus rempli : %.0f %%", worst)
		put(ch)
	})

	// 6. Comptes et jetons
	run(func() {
		ch := Check{ID: "comptes", Title: "Comptes et jetons", Where: "Centre de données > Permissions > Utilisateurs / Jetons d'API"}
		var users []struct {
			UserID string `json:"userid"`
			Enable int    `json:"enable"`
			Expire int64  `json:"expire"`
			Tokens []struct {
				TokenID string `json:"tokenid"`
				Expire  int64  `json:"expire"`
				Privsep int    `json:"privsep"`
			} `json:"tokens"`
		}
		if err := c.get("/access/users", url.Values{"full": {"1"}}, &users); err != nil {
			put(unknown(ch.ID, ch.Title, ch.Where, err))
			return
		}
		if len(users) == 0 { // même pas son propre compte : la liste n'est pas visible avec ces droits
			ch.Level, ch.Summary, ch.Refused = LevelUnknown, "Lecture impossible", true
			ch.Details = []string{"Aucun compte visible avec les droits de ce jeton (User.Modify ou Sys.Audit nécessaire) : la liste ne peut pas être vérifiée."}
			put(ch)
			return
		}
		enabled, noExpiry, expired := 0, 0, 0
		for _, u := range users {
			if u.Enable == 1 {
				enabled++
			}
			if u.Expire > 0 && time.Unix(u.Expire, 0).Before(now) {
				expired++
			}
			for _, t := range u.Tokens {
				if t.Expire == 0 {
					noExpiry++
					ch.Details = append(ch.Details, fmt.Sprintf("Jeton %s!%s sans date d'expiration%s", u.UserID, t.TokenID,
						map[bool]string{true: " (droits complets du compte)", false: ""}[t.Privsep == 0]))
				}
			}
		}
		ch.Level = LevelOK
		ch.Summary = fmt.Sprintf("%d compte(s) actif(s), %d jeton(s) sans expiration", enabled, noExpiry)
		if expired > 0 {
			ch.Level = LevelWarn
			ch.Details = append(ch.Details, fmt.Sprintf("%d compte(s) expiré(s) encore présents : à supprimer s'ils ne servent plus.", expired))
		}
		if noExpiry > 0 {
			ch.Details = append(ch.Details, "Un jeton sans expiration reste valable tant qu'on ne le supprime pas : vérifiez que chacun sert encore. "+
				"Seuls les comptes et jetons visibles par le compte d'audit sont listés.")
		}
		put(ch)
	})

	// 7. Pare-feu
	run(func() {
		ch := Check{ID: "pare-feu", Title: "Pare-feu", Where: "Centre de données > Pare-feu > Options"}
		var dc struct {
			Enable int `json:"enable"`
		}
		if err := c.get("/cluster/firewall/options", nil, &dc); err != nil {
			put(unknown(ch.ID, ch.Title, ch.Where, err))
			return
		}
		var nd struct {
			Enable *int `json:"enable"`
		}
		nodeErr := c.get(base+"/firewall/options", nil, &nd)
		nodeOn := nodeErr == nil && (nd.Enable == nil || *nd.Enable == 1) // absent = activé (valeur par défaut)
		switch {
		case dc.Enable == 1 && nodeOn:
			ch.Level, ch.Summary = LevelOK, "Pare-feu actif (centre de données et nœud)"
		case dc.Enable == 1:
			ch.Level, ch.Summary = LevelWarn, "Pare-feu actif au centre de données, désactivé sur le nœud"
		default:
			ch.Level, ch.Summary = LevelWarn, "Pare-feu de Proxmox désactivé"
			ch.Details = []string{"Avant de l'activer, ajoutez les règles qui autorisent votre accès (port 8006 et SSH depuis votre réseau et Tailscale) : " +
				"un pare-feu activé sans règle peut vous couper l'accès à l'interface web."}
		}
		put(ch)
	})

	// 8. VM et conteneurs sans sauvegarde planifiée
	run(func() {
		ch := Check{ID: "sans-sauvegarde", Title: "VM sans sauvegarde", Where: "Centre de données > Sauvegarde > (tâche) > Modifier"}
		var list []struct {
			VMID int    `json:"vmid"`
			Name string `json:"name"`
			Type string `json:"type"`
		}
		if err := c.get("/cluster/backup-info/not-backed-up", nil, &list); err != nil {
			put(unknown(ch.ID, ch.Title, ch.Where, err))
			return
		}
		sort.Slice(list, func(i, j int) bool { return list[i].VMID < list[j].VMID })
		for _, v := range list {
			ch.VMs = append(ch.VMs, AuditVM{VMID: v.VMID, Name: v.Name, Type: v.Type})
		}
		if len(list) == 0 {
			ch.Level, ch.Summary = LevelOK, "Toutes les VM et conteneurs sont dans une tâche de sauvegarde"
		} else {
			ch.Level, ch.Summary = LevelWarn, fmt.Sprintf("%d VM ou conteneur(s) sans sauvegarde planifiée", len(list))
			ch.Details = []string{"« Sauvegarder maintenant » fait une sauvegarde unique ; pour une sauvegarde régulière, ajoutez la VM à une tâche planifiée dans Proxmox."}
		}
		put(ch)
	})

	wg.Wait()
	r := Report{Node: node, At: now}
	order := []string{"version", "mises-a-jour", "certificat", "sauvegardes", "stockage", "comptes", "pare-feu", "sans-sauvegarde"}
	stores := checks["stockage"].Stores
	for _, id := range order {
		ch := checks[id]
		if id == "sans-sauvegarde" {
			ch.Stores = stores
		}
		if ch.Details == nil {
			ch.Details = []string{}
		}
		if ch.Level == LevelCritical {
			r.Critical = true
		}
		r.Checks = append(r.Checks, ch)
	}
	r.Unreachable = r.failedAll()
	return r
}

// BackupNow lance une sauvegarde unique d'une VM ou d'un conteneur (vzdump), et attend sa fin.
// Droits nécessaires au compte d'audit : VM.Backup sur la VM et Datastore.AllocateSpace sur le stockage.
func (c *Client) BackupNow(vmid int, storage string) error {
	if vmid <= 0 || storage == "" {
		return fmt.Errorf("VM ou stockage manquant")
	}
	return c.do(http.MethodPost, "/nodes/"+url.PathEscape(c.cfg.Node)+"/vzdump", url.Values{
		"vmid": {strconv.Itoa(vmid)}, "storage": {storage}, "mode": {"snapshot"}, "compress": {"zstd"},
		"notes-template": {"{{guestname}} : sauvegarde depuis VM Factory"},
	}, 6*time.Hour)
}

func humanBytes(b int64) string {
	g := float64(b) / (1 << 30)
	if g >= 1000 {
		return fmt.Sprintf("%.1f To", g/1024)
	}
	return fmt.Sprintf("%.0f Go", g)
}
