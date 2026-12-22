package serveur

// Travaux : les opérations longues (créer une VM, l'arrêter, la supprimer…) tournent en arrière-plan.
// La page les voit dans le tableau de bord (« travaux »), avec l'étape en cours, puis le résultat.

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/isogen"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/plan"
	"vmfactory/launcher/internal/pve"
)

// Job : une opération en cours ou terminée depuis peu.
type Job struct {
	ID      int       `json:"id"`
	Server  string    `json:"srv"`
	VMID    int       `json:"vmid"`   // 0 tant que le clone n'existe pas
	Name    string    `json:"nom"`    // nom de la VM
	Action  string    `json:"action"` // creer, demarrer, arrêter, supprimer
	Step    string    `json:"etape"`  // étape en cours, en clair
	State   string    `json:"etat"`   // en_cours, ok, echec
	Message string    `json:"message,omitempty"`
	Account string    `json:"-"` // compte VM Factory qui l'a lancé
	Started time.Time `json:"-"`
	Ended   time.Time `json:"-"`
}

// Jobs : liste des travaux, en mémoire (un redémarrage du serveur l'efface ; les VM, elles, restent).
type Jobs struct {
	mu   sync.Mutex
	next int
	list []*Job
	// Poll : intervalle d'interrogation pendant l'attente de l'agent ; AgentWait : attente maximale.
	Poll      time.Duration
	AgentWait time.Duration
	// OnDeleted : appelé après la suppression d'une VM par VM Factory (le serveur oublie un pfSense supprimé)
	OnDeleted func(srv string, vmid int)
}

// NewJobs : réglages normaux (interrogation toutes les 5 s, 10 minutes au plus pour la configuration).
func NewJobs() *Jobs { return &Jobs{Poll: 5 * time.Second, AgentWait: 10 * time.Minute} }

// keepFinished : durée pendant laquelle un travail terminé reste affiché.
const keepFinished = 10 * time.Minute

func (j *Jobs) start(srv, account, action, name string, vmid int) (*Job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, x := range j.list {
		// Arrêter ou supprimer reste permis pendant une création : la création le voit et s'interrompt.
		if x.State == "en_cours" && x.Server == srv && x.Action == "creer" && x.VMID == vmid && vmid != 0 && (action == "arreter" || action == "supprimer") {
			continue
		}
		if x.State == "en_cours" && x.Server == srv && ((vmid != 0 && x.VMID == vmid) || (name != "" && x.Name == name)) {
			return nil, fmt.Errorf("une opération est déjà en cours sur %s", x.Name)
		}
	}
	j.next++
	job := &Job{ID: j.next, Server: srv, VMID: vmid, Name: name, Action: action, Step: "en attente", State: "en_cours", Account: account, Started: time.Now()}
	j.list = append(j.list, job)
	return job, nil
}

func (j *Jobs) update(job *Job, f func(*Job)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	f(job)
}

// deleting : la VM de cette création est-elle en cours de suppression (ou vient-elle de l'être) depuis VM Factory ?
func (j *Jobs) deleting(job *Job) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, x := range j.list {
		if x.Action == "supprimer" && x.Server == job.Server && x.VMID == job.VMID && !x.Started.Before(job.Started) && x.State != "echec" {
			return true
		}
	}
	return false
}

func (j *Jobs) finish(job *Job, err error, okMsg string) {
	if err != nil && job.Action == "creer" && strings.Contains(err.Error(), errStopped.Error()) && j.deleting(job) {
		err = errDeleted // supprimer commence par arrêter : la VM n'est pas « conservée »
	}
	j.update(job, func(x *Job) {
		x.Ended = time.Now()
		if err != nil {
			x.State, x.Message = "echec", err.Error()
		} else {
			x.State, x.Message = "ok", okMsg
		}
	})
}

// Snapshot : copie des travaux d'un serveur (les plus récents d'abord), sans les terminés trop anciens.
func (j *Jobs) Snapshot(srv string) []Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	keep := j.list[:0]
	out := []Job{}
	for _, x := range j.list {
		if x.State != "en_cours" && time.Since(x.Ended) > keepFinished {
			continue
		}
		keep = append(keep, x)
		if x.Server == srv {
			out = append(out, *x)
		}
	}
	j.list = keep
	sort.Slice(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out
}

// Busy : numéros des VM qui ont une opération en cours (la page grise leurs boutons).
func (j *Jobs) Busy(srv string) map[int]bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[int]bool{}
	for _, x := range j.list {
		if x.State == "en_cours" && x.Server == srv && x.VMID != 0 {
			out[x.VMID] = true
		}
	}
	return out
}

// creating : VM en cours de création (pas encore proposées aux mises à jour ; un pfSense n'est noté qu'à la fin).
func (j *Jobs) creating(srv string) map[int]bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[int]bool{}
	for _, x := range j.list {
		if x.State == "en_cours" && x.Server == srv && x.VMID != 0 && x.Action == "creer" {
			out[x.VMID] = true
		}
	}
	return out
}

// --- Création d'une VM ---

// CreateRequest : le formulaire « Créer une VM ».
type CreateRequest struct {
	Server   string `json:"srv"`
	Template int    `json:"modele"`
	Name     string `json:"nom"`
	CPUs     int    `json:"cpu"`
	MemGB    int    `json:"memoire"`
	User     string `json:"compte"`
	Domain   string `json:"domaine"` // domaine du réseau de la VM (nom complet : <nom>.<domaine>), ex. maison.internal
	Password string `json:"motDePasse"`
	// Network : pont d'un réseau interne (où se trouve au moins un pfSense de VM Factory) ; vide = réseau de la box.
	// Gateway : adresse du pfSense choisi comme passerelle sur ce réseau (vide : le seul pfSense du réseau).
	// AddrMode : « auto » (adresse fixe choisie par VM Factory), « fixe » (IP donnée) ou « dhcp ».
	Network  string `json:"reseau,omitempty"`
	Gateway  string `json:"passerelle,omitempty"`
	AddrMode string `json:"adresse,omitempty"`
	IP       string `json:"ip,omitempty"`
	// reserved : adresses déjà prises sur les réseaux internes (VM du pool), réseau -> adresses
	reserved map[string][]string
	// pfSense (modèle de la famille « pfsense ») : pont du WAN (vide = réseau de la box) et cartes LAN. Le compte est
	// « admin », Password est son mot de passe.
	PfWAN  string        `json:"pf_wan,omitempty"`
	PfIfs  []pve.PfIface `json:"pf_cartes,omitempty"`
	router bool
	// onRouter : appelé quand un pfSense est prêt (le serveur l'enregistre dans son fichier)
	onRouter func(vmid int, pf pve.PfSense)
	// viaAgent : réglages écrits dans la VM par l'agent invité au lieu d'un CD (jeton sans droit d'envoyer d'ISO) ;
	// agentScript : l'agent lab-init du projet, déposé dans la VM (celui du modèle peut ne pas lire ces réglages).
	viaAgent    bool
	agentScript []byte
}

var reVMName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,13}[a-z0-9]$`)

// Family devine la famille d'un modèle d'après son nom (vmf-debian, vmf-alma9…). Seuls les modèles Linux
// sont pris en charge pour l'instant ; pfSense et Windows viendront aux étapes suivantes.
func Family(name string) (string, error) {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "opnsense"):
		return "", errors.New("les modèles OPNsense ne sont pas pris en charge sur Proxmox")
	case strings.Contains(n, "pfsense"):
		return "pfsense", nil
	case strings.Contains(n, "win"):
		return "", errors.New("les modèles Windows ne sont pas pris en charge sur Proxmox")
	case strings.Contains(n, "ubuntu"):
		return "ubuntu", nil
	case strings.Contains(n, "alma") || strings.Contains(n, "rocky") || strings.Contains(n, "rhel") ||
		strings.Contains(n, "centos") || strings.Contains(n, "fedora"):
		return "redhat", nil
	default:
		return "debian", nil
	}
}

// Check vérifie le formulaire. Le mot de passe est choisi par l'utilisateur : aucune règle imposée,
// sauf qu'il ne peut pas être vide (une VM sans mot de passe serait ouverte à tous).
func (r *CreateRequest) Check() error {
	r.Name = strings.TrimSpace(strings.ToLower(r.Name))
	r.User = strings.TrimSpace(r.User)
	r.Domain = strings.TrimSuffix(strings.TrimSpace(strings.ToLower(r.Domain)), ".")
	switch {
	case r.Domain == "":
		return errors.New("indiquez le domaine de la VM (ex. maison.internal : .internal est réservé aux réseaux privés)")
	case !reDomain.MatchString(r.Domain):
		return errors.New("domaine invalide : des mots de lettres, chiffres et tirets séparés par des points (ex. maison.internal)")
	case !reVMName.MatchString(r.Name):
		return errors.New("nom de VM invalide : 2 à 15 caractères, minuscules, chiffres et tirets (ex. srv-web)")
	case r.CPUs < 1 || r.CPUs > 32:
		return errors.New("nombre de processeurs : entre 1 et 32")
	case r.MemGB < 1 || r.MemGB > 128:
		return errors.New("mémoire : entre 1 et 128 Go")
	case r.User == "" && !r.router:
		return errors.New("indiquez le nom du compte à créer dans la VM")
	case r.Password == "":
		return errors.New("choisissez un mot de passe pour ce compte")
	case len(r.Password) > 128 || strings.ContainsAny(r.Password, "\r\n"):
		return errors.New("mot de passe trop long ou contenant un retour à la ligne")
	}
	r.IP = strings.TrimSpace(r.IP)
	switch {
	case r.Network == "":
		r.AddrMode, r.IP = "", ""
	case r.AddrMode == "" || r.AddrMode == "auto" || r.AddrMode == "dhcp":
		r.IP = ""
	case r.AddrMode == "fixe":
		if r.IP == "" {
			return errors.New("indiquez l'adresse IP fixe de la VM (ex. 10.10.10.20)")
		}
	default:
		return errors.New("mode d'adresse inconnu")
	}
	return nil
}

// labCD prépare le plan de la VM et son CD de configuration LABCFG, avec le même code que VirtualBox et VMware.
// modelUser : le compte qui existe déjà dans le modèle ; l'agent le RENOMME en r.User et lui donne r.Password.
func labCD(r CreateRequest, family, modelUser string, net *model.Subnet) (*plan.VM, []byte, error) {
	var subnets []model.Subnet
	sub := ""
	if net != nil { // réseau interne : un seul sous-réseau « lan », passerelle = le pfSense choisi
		sub = "lan"
		n := *net
		n.Name = sub
		subnets = []model.Subnet{n}
	}
	cat := model.Catalog{
		Templates: []model.Template{{
			ID: "proxmox", Name: "Modèle Proxmox", OS: "linux", Role: "endpoint", Kind: "server", Family: family,
			User: modelUser, Password: r.Password,
			HW: model.Hardware{CPUs: r.CPUs, MemoryMB: r.MemGB * 1024, NICModel: "e1000", MaxNICs: 1},
		}},
		Account: model.Account{User: r.User, Password: r.Password},
		Network: model.NetPlan{Subnets: subnets},
	}
	req := model.LabRequest{
		Name: plan.EnvPrefix + "proxmox", Hypervisor: "proxmox", ShortNets: true,
		VMs: []model.VMRequest{{Name: r.Name, Template: "proxmox", User: r.User, Password: r.Password,
			Subnet: sub, IP: r.IP, DHCP: r.AddrMode == "dhcp"}},
		// Réseau interne : son routeur (pfSense) est géré à part ; adresses des VM déjà présentes réservées
		RouterExists: r.Network != "",
	}
	for _, ip := range r.reserved[r.Network] {
		req.Reserved = append(req.Reserved, model.Reservation{Name: "une autre VM ou un pfSense", Subnet: sub, IP: ip})
	}
	lab, err := plan.Resolve(cat, req, nil)
	if err != nil {
		return nil, nil, err
	}
	v := lab.VMs[0]
	v.ConfigFiles["lab.env"] = withDomain(v.ConfigFiles["lab.env"], r.Domain)
	names := make([]string, 0, len(v.ConfigFiles))
	for n := range v.ConfigFiles {
		names = append(names, n)
	}
	sort.Strings(names)
	var files []isogen.File
	for _, n := range names {
		files = append(files, isogen.File{Name: n, Data: v.ConfigFiles[n]})
	}
	return v, isogen.Build("LABCFG", files), nil
}

// reDomain : domaine en minuscules, au moins deux mots séparés par des points (ex. maison.internal).
var reDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// withDomain ajoute le domaine au fichier lab.env : l'agent s'en sert pour le nom complet de la VM et la recherche
// DNS. Sans cette ligne (VirtualBox et VMware), l'agent garde son ancien domaine par défaut.
func withDomain(env []byte, domain string) []byte {
	if domain == "" {
		return env
	}
	return append(env, []byte("LAB_DOMAIN='"+domain+"'\n")...)
}

// Create lance la création d'une VM en arrière-plan ; les erreurs du formulaire sont renvoyées tout de suite.
func (j *Jobs) Create(p Proxmox, account string, r CreateRequest) (*Job, error) {
	c := p.Client
	tmpl, err := c.Template(r.Template)
	if err != nil {
		return nil, err
	}
	family, err := Family(tmpl.Name)
	if err != nil {
		return nil, err
	}
	r.router = family == "pfsense"
	if err := r.Check(); err != nil {
		return nil, err
	}
	cfg := c.Config()
	if r.router {
		return j.createRouterJob(p, account, r)
	}

	guests, err := c.Guests()
	if err != nil {
		return nil, err
	}
	var sn *model.Subnet
	if r.Network != "" {
		net, ok := netOf(cfg, guests, r.Network)
		if !ok {
			return nil, fmt.Errorf("aucun pfSense de VM Factory sur le réseau %s : installez d'abord un pfSense relié à ce pont", r.Network)
		}
		var gw *routerOn
		for i := range net.Routers {
			if r.Gateway == net.Routers[i].IP || (r.Gateway == "" && len(net.Routers) == 1) {
				gw = &net.Routers[i]
			}
		}
		if gw == nil {
			return nil, fmt.Errorf("réseau %s : choisissez la passerelle parmi ses pfSense", r.Network)
		}
		if r.AddrMode == "dhcp" {
			served := false
			for _, x := range net.Routers {
				served = served || x.DHCP != "" || x.Relay != ""
			}
			if !served {
				return nil, fmt.Errorf("aucun serveur DHCP de pfSense (ni relais DHCP) sur %s : choisissez une adresse fixe", r.Network)
			}
		}
		if r.reserved == nil {
			r.reserved = map[string][]string{}
		}
		for _, x := range net.Routers { // adresses des pfSense du réseau : réservées
			r.reserved[r.Network] = append(r.reserved[r.Network], x.IP)
		}
		sn = &model.Subnet{CIDR: net.CIDR, Gateway: gw.IP}
	}
	v, iso, err := labCD(r, family, cfg.ModelUser, sn)
	if err != nil {
		return nil, err
	}
	for _, g := range guests {
		if g.Name == v.DisplayName && g.Template != 1 { // un modèle peut porter le même nom
			return nil, fmt.Errorf("une VM %s existe déjà (%d) : choisissez un autre nom", g.Name, g.VMID)
		}
	}
	job, err := j.start(p.ID, account, "creer", v.DisplayName, 0)
	if err != nil {
		return nil, err
	}
	reply := j.copyOf(job)
	go func() {
		msg, err := j.create(c, job, r, v, iso)
		j.finish(job, err, msg)
	}()
	return reply, nil
}

func (j *Jobs) create(c *pve.Client, job *Job, r CreateRequest, v *plan.VM, iso []byte) (string, error) {
	cfg := c.Config()
	step := func(s string) { j.update(job, func(x *Job) { x.Step = s }) }

	step("clonage du modèle")
	vmid, err := c.CloneFree(r.Template, v.DisplayName)
	if err != nil {
		return "", err
	}
	dropIPs(job.Server, vmid)
	j.update(job, func(x *Job) { x.VMID = vmid })
	kept := func(e error) error { // la VM reste en place pour examen : l'utilisateur peut la supprimer depuis la page
		return fmt.Errorf("%v (la VM %d est conservée pour examen ; supprimez-la depuis « Mes VM »)", e, vmid)
	}

	isoName := pve.ISOName(vmid)
	if !r.viaAgent {
		step("envoi du CD de configuration")
		if err := c.UploadISO(isoName, iso); err != nil {
			return "", kept(err)
		}
	}

	step("réglages (processeurs, mémoire, réseau)")
	set := url.Values{
		"cores":  {strconv.Itoa(v.CPUs)},
		"memory": {strconv.Itoa(v.MemMB)},
		"agent":  {"1"},
	}
	if !r.viaAgent {
		set.Set("ide2", c.ISOVolume(isoName)+",media=cdrom")
	}
	for i, n := range v.NICs {
		val, err := c.NetValue(v.Tmpl.HW.NICModel, n)
		if n.Kind == "internal" { // réseau interne : le pont choisi
			val, err = "e1000,bridge="+r.Network, nil
		}
		if err != nil {
			return "", kept(err)
		}
		set.Set(fmt.Sprintf("net%d", i), val)
	}
	if v.IP != "" { // adresse fixe notée dans la VM (Notes de Proxmox) : réservée pour les créations suivantes
		set.Set("description", "VM Factory\n"+pve.NoteIP(r.Network, v.IP))
	}
	if err := c.SetConfig(vmid, set); err != nil {
		return "", kept(err)
	}

	step("démarrage")
	if err := c.Start(vmid); err != nil {
		return "", kept(err)
	}

	end := time.Now().Add(j.AgentWait)
	if r.viaAgent {
		// Sans CD : la VM démarre une première fois sans réglages, l'agent invité y dépose l'agent VM Factory et les
		// réglages (fichiers « incoming.* »), puis un redémarrage les applique avant le réseau, comme avec le CD.
		step("attente de l'agent invité (premier démarrage)")
		if err := j.waitPing(c, vmid, end); err != nil {
			return "", kept(err)
		}
		step("dépôt des réglages par l'agent invité")
		if err := writeSettings(c, vmid, v.ConfigFiles, r.agentScript); err != nil {
			if e := interrupted(c, vmid); e == errDeleted { // VM arrêtée ou supprimée à la main : message clair
				return "", e
			} else if e != nil {
				err = e
			}
			return "", kept(err)
		}
		step("redémarrage pour appliquer les réglages")
		if err := c.Reboot(vmid); err != nil {
			if e := interrupted(c, vmid); e == errDeleted { // VM arrêtée ou supprimée à la main : message clair
				return "", e
			} else if e != nil {
				err = e
			}
			return "", kept(err)
		}
		time.Sleep(j.Poll) // l'ancienne adresse ne doit pas être prise pour la nouvelle
	}

	// DHCP sur un réseau interne : le serveur DHCP (pfSense) peut être absent ou éteint ; on n'attend pas d'adresse
	dhcpInternal := r.Network != "" && r.AddrMode == "dhcp"
	step("attente de l'adresse IP (premier démarrage)")
	var ips []string
	rebooted := r.viaAgent
	// Adresse fixe : c'est elle qu'on attend (une adresse DHCP prise par le profil d'origine du modèle ne compte pas)
	want := ""
	if m := reLabIP.FindSubmatch(v.ConfigFiles["lab.env"]); m != nil && reLabStatic.Match(v.ConfigFiles["lab.env"]) {
		want = string(m[1])
	}
	poll := j.Poll // surveillance rapprochée : chaque étape n'est vue qu'au passage suivant
	if poll > 2*time.Second {
		poll = 2 * time.Second
	}
	var written time.Time // l'agent a écrit le profil réseau (ou, ensuite, le profil a été activé)
	applied, noExec := false, false
	for !dhcpInternal && time.Now().Before(end) {
		ips, err = c.AgentIPv4(vmid)
		if err == nil && len(ips) > 0 && (want == "" || hasIP(ips, want)) {
			break
		}
		// Agent VM Factory fini mais carte sans adresse, ou sans l'adresse fixe demandée : profil réseau écrit alors
		// que NetworkManager tournait déjà (agent des modèles préparés avant 2i.9) ; le profil d'origine du modèle
		// (DHCP) reste actif jusqu'au démarrage suivant. Un redémarrage, une fois.
		if !rebooted && err == nil {
			if log, e := c.AgentReadFile(vmid, "/var/log/lab-init.log"); e == nil {
				// Adresse fixe : le profil est écrit à la toute fin de la première partie de l'agent. NetworkManager le
				// relit et l'active tout de suite, sans redémarrage ; à défaut (jeton sans ce droit, échec dans la VM),
				// un redémarrage un peu plus tard, sans attendre la fin de l'agent (près d'une minute sans DHCP).
				i := strings.LastIndex(log, "Nouvelle instance")
				if i >= 0 && want != "" && strings.Contains(log[i:], "] Réseau (NetworkManager") {
					if written.IsZero() {
						written = time.Now()
					}
					if !applied && !noExec {
						step("application de l'adresse fixe")
						e := c.ApplyNetwork(vmid)
						var api *pve.APIError
						if e == nil {
							applied, written = true, time.Now()
							continue
						}
						noExec = errors.As(e, &api) && api.Status == 403
					}
				}
				if i >= 0 && (!written.IsZero() && time.Since(written) > 3*j.Poll || !applied && strings.Contains(log[i:], "aucune fonctionnalité demandée")) {
					rebooted = true
					step("redémarrage pour appliquer le réseau")
					if e := c.Reboot(vmid); e != nil {
						if x := interrupted(c, vmid); x == errDeleted {
							return "", x
						} else if x != nil {
							e = x
						}
						return "", kept(e)
					}
					time.Sleep(j.Poll)
					step("attente de l'adresse IP (après redémarrage)")
					continue
				}
			}
		}
		var apiErr *pve.APIError
		if errors.As(err, &apiErr) && apiErr.Status == 403 { // droit manquant : inutile d'attendre
			return "", kept(err)
		}
		if err := interrupted(c, vmid); err == errDeleted {
			return "", err
		} else if err != nil {
			return "", kept(err)
		}
		time.Sleep(poll)
	}
	if !dhcpInternal && len(ips) == 0 {
		return "", kept(fmt.Errorf("pas d'adresse IP après %s : regardez la console de la VM", j.AgentWait))
	}
	if want != "" && !hasIP(ips, want) {
		return "", kept(fmt.Errorf("adresse fixe %s absente après %s (adresses vues : %s) : regardez la console de la VM", want, j.AgentWait, strings.Join(ips, ", ")))
	}
	if want != "" {
		ips = []string{want} // l'adresse fixe en premier (une ancienne adresse DHCP peut rester affichée un moment)
	}

	step("configuration par l'agent VM Factory")
	done := false
	for time.Now().Before(end) {
		// seulement la partie du journal écrite depuis l'arrivée des réglages (« Nouvelle instance »)
		if log, err := c.AgentReadFile(vmid, "/var/log/lab-init.log"); err == nil {
			if i := strings.LastIndex(log, "Nouvelle instance"); i >= 0 && strings.Contains(log[i:], "aucune fonctionnalité demandée") {
				done = true
				break
			}
		}
		if err := interrupted(c, vmid); err == errDeleted {
			return "", err
		} else if err != nil {
			return "", kept(err)
		}
		time.Sleep(poll)
	}
	if dhcpInternal {
		if got, err := c.AgentIPv4(vmid); err == nil && len(got) > 0 {
			ips = got
		} else {
			ips = []string{"(sans adresse pour l'instant : aucun serveur DHCP n'a répondu sur " + r.Network + ")"}
		}
	}
	if !done {
		return "", kept(fmt.Errorf("adresse %s obtenue, mais l'agent n'a pas fini sa configuration après %s", ips[0], j.AgentWait))
	}

	if r.viaAgent { // pas de CD : rien à retirer (l'agent a effacé les réglages déposés une fois appliqués)
		return fmt.Sprintf("VM %d prête : %s@%s", vmid, r.User, ips[0]), nil
	}
	// Le CD contient le mot de passe du compte : une fois la VM configurée, on l'éjecte et on l'efface du
	// Proxmox. L'agent ne le relit pas aux démarrages suivants (VM déjà configurée).
	step("retrait du CD de configuration")
	note := ""
	if err := c.SetConfig(vmid, url.Values{"ide2": {"none,media=cdrom"}}); err != nil {
		note = " (CD non éjecté : " + err.Error() + ")"
	} else if err := c.DeleteISO(isoName); err != nil {
		note = " (CD resté sur le stockage " + cfg.ISOStorage + " : " + err.Error() + ")"
	}
	return fmt.Sprintf("VM %d prête : %s@%s%s", vmid, r.User, ips[0], note), nil
}

// Run lance une opération quelconque en arrière-plan (ex. sauvegarde depuis l'audit).
func (j *Jobs) Run(srv, account, action, name string, vmid int, step, okMsg string, fn func() error) (*Job, error) {
	job, err := j.start(srv, account, action, name, vmid)
	if err != nil {
		return nil, err
	}
	j.update(job, func(x *Job) { x.Step = step })
	reply := j.copyOf(job) // copie pour la réponse : le travail change ensuite en arrière-plan
	go func() { j.finish(job, fn(), okMsg) }()
	return reply, nil
}

// copyOf : copie d'un travail, lue sous verrou (la page la reçoit pendant que le travail continue).
func (j *Jobs) copyOf(job *Job) *Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	c := *job
	return &c
}

// --- Démarrer, arrêter, supprimer ---

// Action lance une action sur une VM de VM Factory (les garde-fous du paquet pve refusent toute autre VM).
func (j *Jobs) Action(p Proxmox, account string, vmid int, action string) (*Job, error) {
	c := p.Client
	if _, err := c.Status(vmid); err != nil { // garde-fou : VM du pool ET de la plage réservée, sinon refus
		return nil, err
	}
	g, err := c.Guest(vmid)
	if err != nil {
		return nil, err
	}
	var run func(int) error
	var okMsg string
	switch action {
	case "demarrer":
		run, okMsg = c.Start, "VM démarrée"
	case "arreter":
		run, okMsg = c.Stop, "VM arrêtée"
	case "supprimer":
		run, okMsg = c.Destroy, "VM supprimée, avec son disque et son CD"
	default:
		return nil, fmt.Errorf("action inconnue : %q", action)
	}
	job, err := j.start(p.ID, account, action, g.Name, vmid)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{"demarrer": "démarrage", "arreter": "arrêt (60 s au plus, puis forcé)", "supprimer": "suppression"}
	j.update(job, func(x *Job) { x.Step = labels[action] })
	reply := j.copyOf(job)
	srv := p.ID
	go func() {
		err := run(vmid)
		if err == nil && action == "supprimer" && j.OnDeleted != nil {
			j.OnDeleted(srv, vmid)
		}
		j.finish(job, err, okMsg)
	}()
	return reply, nil
}

// SnapAction : instantanés d'une VM (créer, revenir, supprimer), en tâche de fond comme les autres actions.
func (j *Jobs) SnapAction(p Proxmox, account string, vmid int, action, name string) (*Job, error) {
	c := p.Client
	if err := pve.CheckSnapName(name); err != nil {
		return nil, err
	}
	if _, err := c.Status(vmid); err != nil { // garde-fou : VM du pool ET de la plage réservée (ou adoptée)
		return nil, err
	}
	g, err := c.Guest(vmid)
	if err != nil {
		return nil, err
	}
	var run func() error
	var step, okMsg string
	switch action {
	case "creer":
		run = func() error { return c.CreateSnapshot(vmid, name, "Instantané créé depuis VM Factory") }
		step, okMsg = "instantané « "+name+" »", "instantané « "+name+" » créé"
	case "revenir":
		run = func() error { return c.RollbackSnapshot(vmid, name) }
		step, okMsg = "retour à l'instantané « "+name+" »", "VM revenue à l'instantané « "+name+" »"
	case "supprimer":
		run = func() error { return c.DeleteSnapshot(vmid, name) }
		step, okMsg = "suppression de l'instantané « "+name+" »", "instantané « "+name+" » supprimé"
	default:
		return nil, fmt.Errorf("action inconnue : %q", action)
	}
	job, err := j.start(p.ID, account, "instantane", g.Name, vmid)
	if err != nil {
		return nil, err
	}
	j.update(job, func(x *Job) { x.Step = step })
	reply := j.copyOf(job)
	go func() { j.finish(job, run(), okMsg) }()
	return reply, nil
}

// waitPing : attend que l'agent invité réponde deux fois de suite (juste après le démarrage, il peut répondre une
// fois puis rester muet un moment).
func (j *Jobs) waitPing(c *pve.Client, vmid int, end time.Time) error {
	for {
		if c.AgentPing(vmid) == nil {
			time.Sleep(j.Poll)
			if c.AgentPing(vmid) == nil {
				return nil
			}
		}
		if time.Now().After(end) {
			return fmt.Errorf("l'agent invité ne répond pas après %s : qemu-guest-agent est-il installé et activé dans le modèle ?", j.AgentWait)
		}
		if err := interrupted(c, vmid); err != nil {
			return err
		}
		time.Sleep(j.Poll)
	}
}

// errStopped, errDeleted : la VM a été arrêtée ou supprimée (à la main) pendant la création : inutile d'attendre la
// fin du délai.
var (
	errStopped = errors.New("la VM a été arrêtée pendant la création : création interrompue")
	errDeleted = errors.New("la VM a été supprimée pendant la création : création interrompue")
)

// interrupted : VM arrêtée ou supprimée pendant les attentes de la création (nil sinon).
func interrupted(c *pve.Client, vmid int) error {
	switch c.CurrentStatus(vmid) {
	case "stopped":
		return errStopped
	case "":
		if _, err := c.Guest(vmid); err != nil && strings.Contains(err.Error(), "introuvable") {
			return errDeleted
		}
	}
	return nil
}

// AgentDir : dossier de l'agent VM Factory dans les VM ; les réglages y sont déposés sous les noms « incoming.<fichier> »
// (l'agent invité ne crée pas de dossier).
const AgentDir = "/var/lib/lab-init"

// writeSettings dépose l'agent VM Factory puis les réglages (lab.env en dernier : sa présence dit à l'agent que tout
// est arrivé).
func writeSettings(c *pve.Client, vmid int, files map[string][]byte, agent []byte) error {
	if len(agent) > 0 {
		if err := c.AgentWriteFile(vmid, "/usr/local/sbin/lab-init", agent); err != nil {
			return fmt.Errorf("dépôt de l'agent VM Factory : %w", err)
		}
	}
	return writeFiles(c, vmid, AgentDir, files)
}

var (
	reLabIP     = regexp.MustCompile(`(?m)^LAB_IP='?([0-9.]+)'?`)
	reLabStatic = regexp.MustCompile(`(?m)^LAB_NET_MODE='?static'?`)
)

// writeFiles dépose les réglages sous les noms « incoming.<fichier> » du dossier dir, lab.env en dernier.
func writeFiles(c *pve.Client, vmid int, dir string, files map[string][]byte) error {
	names := make([]string, 0, len(files))
	for n := range files {
		if n != "lab.env" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	names = append(names, "lab.env")
	for _, n := range names {
		if err := c.AgentWriteFile(vmid, dir+"/incoming."+n, files[n]); err != nil {
			return fmt.Errorf("dépôt de %s : %w", n, err)
		}
	}
	return nil
}
