// Package fauxpve : un FAUX Proxmox VE, qui imite la petite partie de l'API utilisée par VM Factory.
// Il sert à essayer la page sans Proxmox (programme vmf-faux-proxmox) et aux tests automatiques.
// Tout est en mémoire et inventé : aucune vraie VM n'existe.
//
// Réalisé par Julien CHATILLON et François FERMENT.
package fauxpve

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// VM : une VM ou un modèle du faux Proxmox.
type VM struct {
	VMID     int    `json:"vmid"`
	Name     string `json:"name"`
	Pool     string `json:"pool,omitempty"`
	Status   string `json:"status"`
	Template int    `json:"template,omitempty"`
	Type     string `json:"type,omitempty"`
	Node     string `json:"node"`
	Uptime   int64  `json:"uptime,omitempty"`
	NoAgent  bool   `json:"-"` // option « Agent QEMU » désactivée (activée par PUT config, prise en compte au démarrage)
	Mute     bool   `json:"-"` // option activée, mais qemu-guest-agent absent de la VM
	Menu     bool   `json:"-"` // sans agent, le bouton d'alimentation ouvre un menu au lieu d'éteindre (bureau XFCE)
	SysRq    int    `json:"-"` // touches SysRq acceptées par le noyau (kernel.sysrq : 438 Debian, 16 AlmaLinux)
	Keys     string `json:"-"` // touches reçues (sendkey), et « stop » pour un arrêt forcé
	booted   time.Time
	cdrom    string
	changed  time.Time // dernier changement d'état, et état d'avant (retard de /cluster/resources)
	previous string
	pending  []string          // paquets à mettre à jour (simulés)
	reboot   bool              // redémarrage demandé après une mise à jour du noyau
	rebooted bool              // redémarrée depuis son dernier démarrage (NetNeedsReboot)
	snaps    []string          // instantanés
	conf     map[string]string // réglages posés par PUT config (net0, description…)
	majStart time.Time         // mise à jour détachée en cours (2g.10) : début ; zéro = aucune
	files    map[string]string // fichiers écrits par l'agent invité (agent/file-write)
	pfInst   string            // pfSense : instance et adresse LAN une fois lues (gardées si le CD change)
	pfLan    string
}

// exec : une commande lancée par l'agent invité (agent/exec), terminée après « dure ».
type exec struct {
	vmid  int
	start time.Time
	dure  time.Duration
	upg   bool
	out   string // réponse immédiate (lancement et état de la mise à jour détachée)
	lost  bool   // l'agent a redémarré depuis : exec-status échoue
}

type task struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	User      string `json:"user"`
	Status    string `json:"status"`
	StartTime int64  `json:"starttime"`
}

// Fake : l'état du faux Proxmox.
type Fake struct {
	mu        sync.Mutex
	auth      string
	auditAuth string // jeton d'audit accepté (lecture seule + sauvegarde)
	majAuth   string // jeton de mise à jour accepté (seul autorisé à lancer des commandes dans les VM)
	execs     map[int]*exec
	ExecTime  time.Duration // durée simulée d'une mise à jour dans la VM
	// AgentRestart : l'agent invité « redémarre » pendant la mise à jour (il est lui-même mis à jour) : la première
	// lecture d'état échoue, comme sur une vraie VM Debian (« PID does not exist »).
	AgentRestart bool
	// ExecTimeouts : nombre de prochaines commandes de l'agent qui restent sans réponse (« got timeout »), comme
	// juste après le démarrage d'une vraie VM.
	ExecTimeouts int
	// PingTimeouts : nombre de prochains « ping » de l'agent qui restent sans réponse (agent pas encore prêt).
	PingTimeouts int
	vms          map[int]*VM
	hidden       map[int]bool
	backedUp     map[int]int // numéros pris par des VM invisibles pour le jeton (cas réel : VM hors pool)
	isos         map[string]int
	isoData      map[string][]byte // contenu des CD envoyés (pfSense : config.xml et lab.env y sont lisibles)
	tasks        []task
	start        time.Time
	user         string
	AgentIP      time.Duration // délai avant que l'agent invité donne une adresse après le démarrage
	AgentDone    time.Duration // délai avant que l'agent VM Factory ait fini sa configuration
	// NetNeedsReboot : la carte d'une VM n'a son adresse qu'après un redémarrage (modèle dont l'agent écrit le
	// profil réseau quand NetworkManager tourne déjà : profil lu seulement au démarrage suivant)
	NetNeedsReboot bool
	NetApplied     int           // profils réseau activés sans redémarrage (nmcli)
	NmcliFails     bool          // nmcli échoue dans la VM
	LateWait       time.Duration // premier démarrage : attente entre les deux parties de l'agent (réseau sans DHCP)
	NoDHCP         bool          // réseau sans serveur DHCP : avant le redémarrage, aucune adresse (avec NetNeedsReboot)
	Lag            time.Duration // retard de la liste générale sur l'état réel (≈ 10 s sur un vrai Proxmox)
	// Comptes et droits (droits.go)
	roles       map[string]map[string]bool
	users       map[string]bool
	pools       map[string]bool
	tokens      map[string]string
	acl         []aclEntry
	ticket      string
	csrf        string
	challenge   string
	TFA         bool // root@pam a une double authentification (code TFACode)
	AdminLogins int  // connexions root réussies (tests)
	// Cluster : nom du cluster simulé ("" : Proxmox seul). ExtraNodes : autres nœuds listés par /nodes (cluster).
	// Comme sur un vrai cluster, comptes, jetons et droits sont communs à tous les nœuds.
	Cluster    string
	ExtraNodes []string
}

// New crée un faux Proxmox (nœud « pve », pool « vmfactory ») qui n'accepte que ce jeton.
func New(tokenID, secret string) *Fake {
	f := &Fake{
		auth: "PVEAPIToken=" + tokenID + "=" + secret, user: tokenID,
		vms: map[int]*VM{}, backedUp: map[int]int{}, hidden: map[int]bool{8002: true}, isos: map[string]int{},
		execs: map[int]*exec{}, ExecTime: 6 * time.Second,
		start: time.Now(), AgentIP: 8 * time.Second, AgentDone: 15 * time.Second, Lag: 10 * time.Second,
		pools: map[string]bool{"vmfactory": true},
	}
	f.initAccess()
	now := time.Now()
	for _, v := range []*VM{
		{VMID: 100, Name: "service-perso", Status: "running"}, // hors pool : seulement présentée à part
		{VMID: 8000, Name: "vmf-srv-web", Pool: "vmfactory", Status: "running", booted: now.Add(-time.Hour),
			pending: []string{"linux-image-amd64", "openssl", "libssl3t64"}},
		{VMID: 8001, Name: "vmf-client", Pool: "vmfactory", Status: "stopped",
			pending: []string{"curl", "libcurl4t64", "tzdata", "base-files", "bash"}},
		{VMID: 9001, Name: "vmf-debian", Pool: "vmfactory", Template: 1, Status: "stopped"},
		{VMID: 9002, Name: "vmf-pfsense", Pool: "vmfactory", Template: 1, Status: "stopped"},
	} {
		v.Node = "pve"
		f.vms[v.VMID] = v
	}
	f.tasks = []task{
		{"qmstart", "100", "root@pam", "OK", now.Unix() - 600}, // tâche d'une autre VM : à cacher
		{"qmclone", "9001", tokenID, "OK", now.Unix() - 3700},
		{"qmstart", "8000", tokenID, "OK", now.Unix() - 3600},
		{"vzdump", "", "root@pam", "OK", now.Unix() - 26*3600}, // sauvegarde planifiée de cette nuit
	}
	return f
}

func (f *Fake) addTask(typ string, id int) string {
	f.tasks = append(f.tasks, task{typ, strconv.Itoa(id), f.user, "OK", time.Now().Unix()})
	return fmt.Sprintf("UPID:pve:%08X:%s:%d:", len(f.tasks), typ, id)
}

func reply(w http.ResponseWriter, v interface{}) {
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": v})
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": nil, "errors": map[string]string{"vmid": msg}})
}

// ServeHTTP répond comme l'API de Proxmox (/api2/json/...).
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		_ = r.ParseMultipartForm(32 << 20)
	} else {
		_ = r.ParseForm()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/api2/json")
	// Autres nœuds du cluster simulé : leurs LECTURES (état, stockages, tâches…) sont celles du nœud « pve ».
	// Toutes les VM sont sur « pve » : un serveur déclaré sur un autre nœud n'en voit aucune et ne peut pas en créer.
	for _, n := range f.ExtraNodes {
		if r.Method == http.MethodGet && strings.HasPrefix(p, "/nodes/"+n+"/") {
			p = "/nodes/pve/" + strings.TrimPrefix(p, "/nodes/"+n+"/")
		}
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")
	now := time.Now()
	t := now.Sub(f.start).Seconds()
	who := f.who(r)
	if f.access(w, r, p, who) {
		return
	}
	if who == "main" && f.guard(w, r, p, parts) {
		return
	}

	switch {
	case p == "/version":
		reply(w, map[string]string{"version": "9.2.24"})
	case p == "/cluster/resources":
		// Comme un vrai Proxmox, cette liste n'est rafraîchie que toutes les 10 s : l'état peut avoir du retard.
		list := make([]VM, 0, len(f.vms))
		for _, v := range f.vms {
			x := *v
			if !v.changed.IsZero() && now.Sub(v.changed) < f.Lag {
				x.Status = v.previous
			}
			list = append(list, x)
		}
		sort.Slice(list, func(a, b int) bool { return list[a].VMID < list[b].VMID })
		reply(w, list)
	case p == "/nodes":
		nodes := []map[string]string{{"node": "pve", "status": "online"}}
		for _, n := range f.ExtraNodes {
			nodes = append(nodes, map[string]string{"node": n, "status": "online"})
		}
		reply(w, nodes)
	case p == "/cluster/status":
		st := []map[string]interface{}{{"type": "node", "name": "pve", "local": 1}}
		if f.Cluster != "" {
			st = append(st, map[string]interface{}{"type": "cluster", "name": f.Cluster, "nodes": 1 + len(f.ExtraNodes)})
			for _, n := range f.ExtraNodes {
				st = append(st, map[string]interface{}{"type": "node", "name": n, "local": 0})
			}
		}
		reply(w, st)
	case p == "/nodes/pve/storage":
		reply(w, []map[string]interface{}{
			{"storage": "local", "type": "dir", "content": "iso,vztmpl,backup", "used": 85 << 30, "total": 100 << 30, "active": 1},
			{"storage": "local-lvm", "type": "lvmthin", "content": "images,rootdir", "used": 180 << 30, "total": 900 << 30, "active": 1},
		})
	// --- lectures de l'audit (valeurs choisies pour montrer les trois niveaux) ---
	case p == "/nodes/pve/apt/update":
		reply(w, []map[string]string{
			{"Package": "pve-manager", "OldVersion": "9.2.24", "Version": "9.3.1", "Origin": "Proxmox"},
			{"Package": "openssl", "OldVersion": "3.5.1-1", "Version": "3.5.1-2", "Origin": "Debian"},
		})
	case p == "/nodes/pve/certificates/info":
		reply(w, []map[string]interface{}{{"filename": "pve-ssl.pem", "notafter": now.Add(30 * 24 * time.Hour).Unix()}})
	case p == "/cluster/backup":
		reply(w, []map[string]interface{}{{"id": "backup-1", "enabled": 1, "schedule": "03:00", "storage": "local"}})
	case p == "/access/users":
		reply(w, []map[string]interface{}{
			{"userid": "root@pam", "enable": 1, "expire": 0},
			{"userid": "vmfactory@pve", "enable": 1, "expire": 0, "tokens": []map[string]interface{}{{"tokenid": "demo", "expire": 0, "privsep": 0}}},
		})
	case p == "/cluster/firewall/options":
		reply(w, map[string]int{"enable": 0})
	case p == "/nodes/pve/firewall/options":
		reply(w, map[string]int{})
	case p == "/cluster/backup-info/not-backed-up":
		var out []map[string]interface{}
		for _, id := range []int{100, 8001} {
			if v := f.vms[id]; v != nil { // une sauvegarde unique ne la retire pas : seule une tâche PLANIFIÉE compte
				out = append(out, map[string]interface{}{"vmid": id, "name": v.Name, "type": "qemu"})
			}
		}
		reply(w, out)
	case p == "/nodes/pve/vzdump" && r.Method == http.MethodPost:
		id, _ := strconv.Atoi(r.PostForm.Get("vmid"))
		f.backedUp[id]++
		reply(w, f.addTask("vzdump", id))
	case p == "/nodes/pve/network":
		reply(w, []map[string]string{{"iface": "vmbr0", "comments": "Réseau de la box"}, {"iface": "vmbr1"},
			{"iface": "lab1", "comments": "Réseau a (labo)"}, {"iface": "lab2", "comments": "Réseau b (labo)"}, {"iface": "lab3"}})
	case p == "/pools":
		out := []map[string]string{}
		for id := range f.pools {
			out = append(out, map[string]string{"poolid": id})
		}
		reply(w, out)
	case p == "/nodes/pve/status": // valeurs qui bougent un peu, pour voir le rafraîchissement
		used := 10.0 + math.Sin(t/30)
		for _, v := range f.vms {
			if v.Status == "running" && v.Pool != "" {
				used++
			}
		}
		reply(w, map[string]interface{}{
			"cpu": 0.18 + 0.12*math.Sin(t/20), "cpuinfo": map[string]int{"cpus": 8},
			"memory":  map[string]int64{"total": 32 << 30, "used": int64(used * (1 << 30))},
			"loadavg": []string{fmt.Sprintf("%.2f", 0.6+0.3*math.Sin(t/20))}, "uptime": int64(t) + 86400,
			"pveversion": "pve-manager/9.2.24/demo",
		})
	case p == "/nodes/pve/storage/local-lvm/status":
		reply(w, map[string]interface{}{"type": "lvmthin", "used": 180 << 30, "total": 900 << 30})
	case p == "/nodes/pve/tasks":
		out := []task{}
		for i := len(f.tasks) - 1; i >= 0; i-- {
			if tf := r.Form.Get("typefilter"); tf == "" || f.tasks[i].Type == tf {
				out = append(out, f.tasks[i])
			}
		}
		reply(w, out)
	case len(parts) == 5 && parts[2] == "tasks" && parts[4] == "status":
		st := "OK" // tâches instantanées
		if strings.Contains(parts[3], "qmshutdown-refus") {
			st = "VM quit/powerdown failed - got timeout"
		}
		reply(w, map[string]string{"status": "stopped", "exitstatus": st})
	case p == "/nodes/pve/storage/local/upload" && r.Method == http.MethodPost:
		name := ""
		if r.MultipartForm != nil && len(r.MultipartForm.File["filename"]) > 0 {
			name = r.MultipartForm.File["filename"][0].Filename
		}
		f.isos[name] = 1
		if r.MultipartForm != nil && len(r.MultipartForm.File["filename"]) > 0 {
			if fh, err := r.MultipartForm.File["filename"][0].Open(); err == nil {
				data, _ := io.ReadAll(fh)
				fh.Close()
				if f.isoData == nil {
					f.isoData = map[string][]byte{}
				}
				f.isoData[name] = data
			}
		}
		reply(w, f.addTask("imgcopy", 0))
	case strings.HasPrefix(p, "/nodes/pve/storage/local/content/") && r.Method == http.MethodDelete:
		name := strings.TrimPrefix(p, "/nodes/pve/storage/local/content/local:iso/")
		if f.isos[name] == 0 {
			fail(w, 404, "volume does not exist")
			return
		}
		delete(f.isos, name)
		reply(w, f.addTask("imgdel", 0))
	case len(parts) >= 4 && parts[2] == "qemu":
		f.qemu(w, r, parts[3:], now, who != "audit")
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func (f *Fake) qemu(w http.ResponseWriter, r *http.Request, parts []string, now time.Time, maj bool) {
	id, _ := strconv.Atoi(parts[0])
	v := f.vms[id]
	if v == nil {
		fail(w, 500, fmt.Sprintf("Configuration file 'nodes/pve/qemu-server/%d.conf' does not exist", id))
		return
	}
	what := strings.Join(parts[1:], "/")
	switch {
	case what == "clone" && r.Method == http.MethodPost:
		n, _ := strconv.Atoi(r.PostForm.Get("newid"))
		if f.vms[n] != nil || f.hidden[n] {
			fail(w, 500, fmt.Sprintf("unable to create VM %d: config file already exists", n))
			return
		}
		f.vms[n] = &VM{changed: now, previous: "stopped", VMID: n, Name: r.PostForm.Get("name"), Pool: r.PostForm.Get("pool"), Status: "stopped", Node: "pve"}
		reply(w, f.addTask("qmclone", id))
	case what == "config" && r.Method == http.MethodPut:
		if cd := r.PostForm.Get("ide2"); cd != "" {
			v.cdrom = cd
		}
		if v.conf == nil {
			v.conf = map[string]string{}
		}
		for k := range r.PostForm {
			v.conf[k] = r.PostForm.Get(k)
		}
		reply(w, nil)
	case what == "config" && r.Method == http.MethodGet:
		out := map[string]string{"name": v.Name, "ostype": "l26"}
		for k, x := range v.conf {
			out[k] = x
		}
		if v.cdrom != "" {
			out["ide2"] = v.cdrom
		}
		reply(w, out)
	case what == "pending":
		list := []map[string]interface{}{{"key": "ostype", "value": "l26"}}
		on := map[string]interface{}{"key": "agent", "value": "1"}
		if v.NoAgent {
			on = map[string]interface{}{"key": "agent"}
			if x := v.conf["agent"]; x != "" {
				on["pending"] = x
			}
		}
		reply(w, append(list, on))
	case strings.HasPrefix(what, "agent/") && v.NoAgent:
		fail(w, 500, "No QEMU guest agent configured")
	case strings.HasPrefix(what, "agent/") && v.Mute:
		fail(w, 500, "QEMU guest agent is not running")
	case what == "status/start" && r.Method == http.MethodPost:
		if v.conf["agent"] != "" {
			v.NoAgent = false
		}
		v.previous, v.changed = v.Status, now
		v.Status, v.booted, v.reboot, v.rebooted = "running", now, false, false
		reply(w, f.addTask("qmstart", id))
	case what == "status/reboot" && r.Method == http.MethodPost:
		if v.Status != "running" {
			fail(w, 500, "VM is not running")
			return
		}
		v.booted, v.rebooted = now, true
		reply(w, f.addTask("qmreboot", id))
	case what == "status/shutdown" && v.Menu && (v.NoAgent || v.Mute) && r.PostForm.Get("forceStop") != "1":
		reply(w, f.addTask("qmshutdown-refus", id))
	case what == "sendkey" && r.Method == http.MethodPut:
		k := strings.TrimPrefix(r.PostForm.Get("key"), "alt-sysrq-")
		v.Keys += k
		if k == "o" && v.SysRq&128 != 0 {
			v.previous, v.changed, v.Status = v.Status, now, "stopped"
		}
		reply(w, nil)
	case (what == "status/shutdown" || what == "status/stop") && r.Method == http.MethodPost:
		if what == "status/stop" {
			v.Keys += " stop"
		}
		v.previous, v.changed = v.Status, now
		v.Status = "stopped"
		reply(w, f.addTask(map[string]string{"status/shutdown": "qmshutdown", "status/stop": "qmstop"}[what], id))
	case what == "" && r.Method == http.MethodDelete:
		if v.Status == "running" {
			fail(w, 500, "VM is running - destroy failed")
			return
		}
		delete(f.vms, id)
		reply(w, f.addTask("qmdestroy", id))
	case what == "status/current":
		reply(w, map[string]string{"status": v.Status, "qmpstatus": v.Status})
	case what == "agent/network-get-interfaces":
		if v.Status != "running" || now.Sub(v.booted) < f.AgentIP {
			fail(w, 500, "QEMU guest agent is not running")
			return
		}
		ifs := []map[string]interface{}{
			{"name": "lo", "ip-addresses": []map[string]string{{"ip-address": "127.0.0.1", "ip-address-type": "ipv4"}}},
		}
		// adresse : fixe (lab.env) une fois l'agent VM Factory passé ; sinon, ou avant le redémarrage qui applique le
		// profil réseau (NetNeedsReboot), adresse DHCP du profil d'origine du modèle, ou aucune sur un réseau sans DHCP
		addr := fmt.Sprintf("192.0.2.%d", (50+id)%250)
		static := f.staticIP(v)
		switch {
		case static != "" && (!f.NetNeedsReboot || v.rebooted) && now.Sub(v.booted) >= f.AgentDone:
			addr = static
		case f.NetNeedsReboot && !v.rebooted && f.NoDHCP:
			addr = ""
		}
		if addr != "" {
			ifs = append(ifs, map[string]interface{}{"name": "ens18", "ip-addresses": []map[string]string{{"ip-address": addr, "ip-address-type": "ipv4"}}})
		}
		// pfSense configuré (instance installée et redémarré depuis) : adresses de ses LAN, d'après son config.xml
		if _, lan := f.pfState(v); lan != "" && now.Sub(v.booted) >= f.AgentDone {
			ifs = append(ifs, map[string]interface{}{"name": "em1", "ip-addresses": []map[string]string{{"ip-address": lan, "ip-address-type": "ipv4"}}})
		}
		reply(w, map[string]interface{}{"result": ifs})
	// --- mise à jour (2d.4) : comme sur Proxmox VE 9, lancer une commande exige VM.GuestAgent.Unrestricted,
	// que seul le jeton de mise à jour possède ; l'instantané exige VM.Snapshot (idem).
	case strings.HasPrefix(what, "agent/") && (v.Status != "running" || now.Sub(v.booted) < f.AgentIP):
		fail(w, 500, "QEMU guest agent is not running")
	case what == "snapshot" && r.Method == http.MethodGet: // liste (VM.Audit suffit), « current » en dernier comme Proxmox
		list := []map[string]interface{}{}
		for i, n := range v.snaps {
			list = append(list, map[string]interface{}{"name": n, "snaptime": 1700000000 + i, "description": ""})
		}
		reply(w, append(list, map[string]interface{}{"name": "current", "description": "You are here!"}))
	case (what == "agent/exec" || what == "agent/exec-status" || strings.HasPrefix(what, "snapshot")) && !maj:
		priv := map[bool]string{true: "VM.Snapshot", false: "VM.GuestAgent.Unrestricted"}[strings.HasPrefix(what, "snapshot")]
		fail(w, 403, fmt.Sprintf("Permission check failed (/vms/%d, %s)", id, priv))
	case what == "agent/ping":
		if f.PingTimeouts > 0 {
			f.PingTimeouts--
			fail(w, 500, fmt.Sprintf("VM %d qga command 'guest-ping' failed - got timeout", id))
			return
		}
		reply(w, map[string]interface{}{"result": map[string]string{}})
	case what == "agent/get-osinfo":
		reply(w, map[string]interface{}{"result": map[string]string{"id": "debian", "pretty-name": "Debian GNU/Linux 13 (trixie)"}})
	case what == "agent/exec" && r.Method == http.MethodPost:
		if f.ExecTimeouts > 0 {
			f.ExecTimeouts--
			fail(w, 500, fmt.Sprintf("VM %d qga command 'guest-exec' failed - got timeout", id))
			return
		}
		cmd := strings.Join(r.PostForm["command"], " ")
		pid := 1000 + len(f.execs)
		if strings.Contains(cmd, "nmcli connection up") || strings.Contains(cmd, "nmcli --wait") {
			if f.NmcliFails {
				fail(w, 500, "guest-exec failed")
				return
			}
			v.rebooted = true // même effet que le redémarrage : profil « lab » actif
			f.NetApplied++
			f.execs[pid] = &exec{vmid: id, start: now, out: "ok\n"}
			reply(w, map[string]int{"pid": pid})
			return
		}
		switch {
		case strings.Contains(cmd, "VMF-LANCER-MAJ"): // lancement détaché : rend la main tout de suite
			v.majStart = now
			f.execs[pid] = &exec{vmid: id, start: now, out: "VMF-LANCE\n"}
			reply(w, map[string]int{"pid": pid})
			return
		case strings.Contains(cmd, "VMF-ETAT-MAJ"):
			e := &exec{vmid: id, start: now, out: "VMF-EN-COURS\n"}
			if f.AgentRestart && !v.majStart.IsZero() && now.Sub(v.majStart) < f.ExecTime {
				e.lost = true // l'agent a redémarré : ce numéro de commande n'existe plus
			}
			if !v.majStart.IsZero() && now.Sub(v.majStart) >= f.ExecTime {
				e.out = "VMF-FIN 0\n" + f.upgradeLog(v)
				v.majStart = time.Time{}
			}
			f.execs[pid] = e
			reply(w, map[string]int{"pid": pid})
			return
		}
		upg := strings.Contains(cmd, "VMF-METTRE-A-JOUR")
		if !upg && !strings.Contains(cmd, "VMF-VERIFIER") {
			fail(w, 500, "commande inattendue")
			return
		}
		e := &exec{vmid: id, start: now, dure: time.Second, upg: upg}
		if upg {
			e.dure = f.ExecTime
		}
		f.execs[pid] = e
		reply(w, map[string]int{"pid": pid})
	case what == "agent/exec-status":
		pid, _ := strconv.Atoi(r.Form.Get("pid"))
		e := f.execs[pid]
		if e == nil || e.vmid != id || e.lost {
			fail(w, 500, "Agent error: PID does not exist")
			return
		}
		if e.out != "" {
			reply(w, map[string]interface{}{"exited": 1, "exitcode": 0, "out-data": e.out})
			return
		}
		if now.Sub(e.start) < e.dure {
			reply(w, map[string]int{"exited": 0})
			return
		}
		var out strings.Builder
		if e.upg {
			out.WriteString(f.upgradeLog(v))
		} else {
			for _, p := range v.pending {
				out.WriteString("VMF-PAQUET " + p + "\n")
			}
		}
		if v.reboot {
			out.WriteString("VMF-REDEMARRER\n")
		}
		reply(w, map[string]interface{}{"exited": 1, "exitcode": 0, "out-data": out.String()})
	case what == "snapshot" && r.Method == http.MethodPost:
		v.snaps = append(v.snaps, r.PostForm.Get("snapname"))
		reply(w, f.addTask("qmsnapshot", id))
	case strings.HasPrefix(what, "snapshot/"): // snapshot/<nom>/rollback (POST) ou snapshot/<nom> (DELETE)
		name := strings.TrimSuffix(strings.TrimPrefix(what, "snapshot/"), "/rollback")
		i := -1
		for k, n := range v.snaps {
			if n == name {
				i = k
			}
		}
		switch {
		case i < 0:
			fail(w, 500, "snapshot '"+name+"' does not exist")
		case strings.HasSuffix(what, "/rollback") && r.Method == http.MethodPost:
			v.Status = "stopped" // instantané sans la mémoire : la VM repart éteinte
			reply(w, f.addTask("qmrollback", id))
		case r.Method == http.MethodDelete:
			v.snaps = append(v.snaps[:i], v.snaps[i+1:]...)
			reply(w, f.addTask("qmdelsnapshot", id))
		default:
			fail(w, 501, "method not implemented")
		}
	case what == "agent/file-write" && r.Method == http.MethodPost:
		if v.files == nil {
			v.files = map[string]string{}
		}
		content := r.PostForm.Get("content")
		if r.PostForm.Get("encode") == "0" { // contenu déjà en base64 (comme l'attend l'agent invité)
			raw, err := base64.StdEncoding.DecodeString(content)
			if err != nil {
				fail(w, 400, "content: invalid base64")
				return
			}
			content = string(raw)
		}
		v.files[r.PostForm.Get("file")] = content
		reply(w, nil)
	case what == "agent/file-read":
		if v.Status != "running" || now.Sub(v.booted) < f.AgentIP {
			fail(w, 500, "QEMU guest agent is not running")
			return
		}
		if r.Form.Get("file") == "/var/db/labinit/instance-id" { // pfSense : écrit par labinit.sh une fois config.xml installé
			if id, _ := f.pfState(v); id != "" && now.Sub(v.booted) >= f.AgentDone {
				reply(w, map[string]interface{}{"content": id + "\n"})
			} else {
				fail(w, 500, "guest-file-open failed: No such file or directory")
			}
			return
		}
		if r.Form.Get("file") == "/var/log/labinit.log" {
			reply(w, map[string]interface{}{"content": f.pfPatchLog(v)})
			return
		}
		log := "lab-init : démarrage\n"
		// réglages présents (CD dans le lecteur, ou déposés par l'agent invité puis appliqués au redémarrage)
		configured := v.cdrom != "" && !strings.HasPrefix(v.cdrom, "none")
		if _, ok := v.files["/var/lib/lab-init/incoming.lab.env"]; ok {
			configured = true
		}
		if now.Sub(v.booted) >= f.AgentDone {
			if configured {
				log += "Nouvelle instance (essai) : configuration initiale\n"
				log += "[early] Réseau (NetworkManager, carte ens18) : essai\n"
			}
			if f.LateWait > 0 && !v.rebooted && now.Sub(v.booted) < f.LateWait {
				reply(w, map[string]interface{}{"content": log})
				return
			}
			log += "lab-init : aucune fonctionnalité demandée\n"
		}
		reply(w, map[string]interface{}{"content": log})
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// AcceptAudit : accepte aussi ce jeton d'audit.
func (f *Fake) AcceptAudit(tokenID, secret string) {
	f.auditAuth = "PVEAPIToken=" + tokenID + "=" + secret
}

// AcceptMaj : accepte aussi ce jeton de mise à jour.
func (f *Fake) AcceptMaj(tokenID, secret string) {
	f.majAuth = "PVEAPIToken=" + tokenID + "=" + secret
}

// Snapshots : instantanés d'une VM (pour les tests).
func (f *Fake) Snapshots(id int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v := f.vms[id]; v != nil {
		return append([]string(nil), v.snaps...)
	}
	return nil
}

// Backups : nombre de sauvegardes lancées pour une VM (pour les tests).
func (f *Fake) Backups(id int) int { f.mu.Lock(); defer f.mu.Unlock(); return f.backedUp[id] }

// ISOs : noms des CD présents sur le stockage « local » (pour les tests).
// ISOData : contenu d'un CD envoyé (nil s'il n'existe pas).
func (f *Fake) ISOData(name string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.isoData[name]
}

func (f *Fake) ISOs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for n := range f.isos {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Get renvoie une copie d'une VM (pour les tests).
func (f *Fake) Get(id int) (VM, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v := f.vms[id]; v != nil {
		return *v, true
	}
	return VM{}, false
}

// CDROM : lecteur CD d'une VM (pour les tests).
func (f *Fake) CDROM(id int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v := f.vms[id]; v != nil {
		return v.cdrom
	}
	return ""
}

// upgradeLog : journal simulé d'une mise à jour, qui vide la liste des paquets en attente.
func (f *Fake) upgradeLog(v *VM) string {
	var out strings.Builder
	out.WriteString("Lecture des listes de paquets...\n")
	for _, p := range v.pending {
		fmt.Fprintf(&out, "Paramétrage de %s ...\n", p)
		if strings.HasPrefix(p, "linux-image") {
			v.reboot = true
		}
	}
	fmt.Fprintf(&out, "%d mis à jour, 0 nouvellement installés, 0 à enlever et 0 non mis à jour.\n", len(v.pending))
	v.pending = nil
	if v.reboot {
		out.WriteString("VMF-REDEMARRER\n")
	}
	return out.String()
}

// File : contenu d'un fichier écrit dans une VM par l'agent invité (tests).
func (f *Fake) File(vmid int, path string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.vms[vmid]
	if v == nil {
		return "", false
	}
	c, ok := v.files[path]
	return c, ok
}

// AddGuest ajoute une VM ou un modèle (tests : modèle d'un autre pool, par exemple).
func (f *Fake) AddGuest(v VM) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v.Node == "" {
		v.Node = "pve"
	}
	if v.Pool != "" {
		f.pools[v.Pool] = true
	}
	f.vms[v.VMID] = &v
}

// Conf : réglage d'une VM posé par VM Factory (tests : « net0 », « description »).
func (f *Fake) Conf(id int, key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.vms[id]; ok && v.conf != nil {
		return v.conf[key]
	}
	return ""
}

// PowerOff éteint une VM comme le bouton « Arrêter » de Proxmox (tests : VM arrêtée pendant une création).
func (f *Fake) PowerOff(id int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.vms[id]; ok {
		v.previous, v.changed, v.Status = v.Status, time.Now(), "stopped"
	}
}

// State : état d'une VM et touches reçues (tests).
func (f *Fake) State(id int) (status, keys string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vms[id].Status, f.vms[id].Keys
}

// Remove supprime une VM comme le ferait l'interface de Proxmox (tests).
func (f *Fake) Remove(id int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.vms, id)
}

var (
	reFakeInstance = regexp.MustCompile(`LAB_INSTANCE_ID='?([0-9a-f]+)`)
	reFakeLan      = regexp.MustCompile(`(?s)<lan>.*?<ipaddr>([0-9.]+)</ipaddr>`)
)

// pfState : réglages de pfSense reçus (agent invité ou CD) : identifiant d'instance et adresse LAN (vides sinon).
func (f *Fake) pfState(v *VM) (instance, lan string) {
	var src []byte
	if env, ok := v.files["/var/db/labinit/incoming.lab.env"]; ok {
		src = []byte(env + v.files["/var/db/labinit/incoming.config.xml"])
	} else if i := strings.Index(v.cdrom, ":iso/"); i >= 0 {
		src = f.isoData[strings.SplitN(v.cdrom[i+5:], ",", 2)[0]]
	}
	if m := reFakeInstance.FindSubmatch(src); m != nil {
		v.pfInst = string(m[1])
	}
	if m := reFakeLan.FindSubmatch(src); m != nil {
		v.pfLan = string(m[1])
	}
	return v.pfInst, v.pfLan
}

var (
	reFakeIP     = regexp.MustCompile(`(?m)^LAB_IP='?([0-9.]+)'?`)
	reFakeStatic = regexp.MustCompile(`(?m)^LAB_NET_MODE='?static'?`)
)

// staticIP : adresse fixe des réglages reçus par la VM (CD ou agent invité), "" en DHCP ou sans réglages.
func (f *Fake) staticIP(v *VM) string {
	src := []byte(v.files["/var/lib/lab-init/incoming.lab.env"])
	if i := strings.Index(v.cdrom, ":iso/"); i >= 0 {
		src = append(src, f.isoData[strings.SplitN(v.cdrom[i+5:], ",", 2)[0]]...)
	}
	if m := reFakeIP.FindSubmatch(src); m != nil && reFakeStatic.Match(src) {
		return string(m[1])
	}
	return ""
}

var reFakePatch = regexp.MustCompile(`VMF_PATCH_ID='([^']+)'`)

// pfPatchLog : journal de labinit.sh d'un pfSense, avec la modification reçue (CD ou agent invité) appliquée.
func (f *Fake) pfPatchLog(v *VM) string {
	log := "2026-01-01 00:00:00 Nouvelle instance : installation de config.xml\n"
	src := []byte(v.files["/var/db/labinit/incoming.patch.env"])
	if i := strings.Index(v.cdrom, ":iso/"); i >= 0 {
		src = append(src, f.isoData[strings.SplitN(v.cdrom[i+5:], ",", 2)[0]]...)
	}
	for _, m := range reFakePatch.FindAllSubmatch(src, -1) {
		log += "2026-01-01 00:00:01 Modification " + string(m[1]) + " : essai\n2026-01-01 00:00:02   OK : modification simulée\n"
	}
	return log
}
