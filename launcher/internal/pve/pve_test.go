package pve

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/plan"
)

const exampleConfig = `# commentaire
url = "https://192.0.2.10:8006"
node = "pve"
pool = "vmfactory"
iso_storage = "local"
token_id = "vmfactory@pve!lanceur"
token_secret = "00000000-0000-0000-0000-000000000000"   # exemple
fingerprint = "AA:BB"
wan_bridge = "vmbr0"
vmid_min = 8000
vmid_max = 8999

[reseaux]
lan_server = "vmbr101"
lan_client = "vmbr102"
`

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "proxmox.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadConfig(t *testing.T) {
	cfg, err := LoadConfig(writeConfig(t, exampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Node != "pve" || cfg.VMIDMin != 8000 || cfg.VMIDMax != 8999 || cfg.TokenID != "vmfactory@pve!lanceur" {
		t.Fatalf("lecture incorrecte : %+v", cfg)
	}
	if cfg.Bridges["lan_server"] != "vmbr101" || cfg.Bridges["lan_client"] != "vmbr102" {
		t.Fatalf("section [reseaux] mal lue : %v", cfg.Bridges)
	}
	// Erreurs attendues : clé inconnue, nombre entre guillemets, champ obligatoire absent
	for _, bad := range []string{
		"inconnue = \"x\"\n" + exampleConfig,
		strings.Replace(exampleConfig, "vmid_min = 8000", `vmid_min = "8000"`, 1),
		strings.Replace(exampleConfig, `node = "pve"`, "", 1),
		strings.Replace(exampleConfig, "https://", "http://", 1),
	} {
		if _, err := LoadConfig(writeConfig(t, bad)); err == nil {
			t.Errorf("configuration invalide acceptée :\n%s", bad)
		}
	}
}

// fakePVE : faux serveur Proxmox, en HTTPS avec un certificat autosigné (comme un vrai Proxmox).
type fakePVE struct {
	mu      sync.Mutex
	guests  []Guest
	calls   []string
	cloned  map[string]string // paramètres du dernier clonage
	config  map[string]string // paramètres du dernier réglage
	srv     *httptest.Server
	badAuth bool
}

func newFake(t *testing.T) *fakePVE {
	f := &fakePVE{guests: []Guest{
		{VMID: 100, Name: "service-perso", Status: "running"}, // hors pool : ne doit jamais être touchée
		{VMID: 8000, Name: "vmf-ancienne", Pool: "vmfactory", Status: "stopped"},
		{VMID: 9001, Name: "vmf-debian", Pool: "vmfactory", Template: 1, Status: "stopped"},
	}}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refus TLS attendus dans les tests : pas de bruit
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePVE) reply(w http.ResponseWriter, data interface{}) {
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": data})
}

func (f *fakePVE) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "PVEAPIToken=vmfactory@pve!lanceur=00000000-0000-0000-0000-000000000000" {
		w.WriteHeader(http.StatusUnauthorized)
		f.badAuth = true
		return
	}
	_ = r.ParseForm()
	p := strings.TrimPrefix(r.URL.Path, "/api2/json")
	f.calls = append(f.calls, r.Method+" "+p)
	switch {
	case p == "/version":
		f.reply(w, map[string]string{"version": "9.1.2"})
	case p == "/cluster/resources":
		f.reply(w, f.guests)
	case r.Method == http.MethodPost && p == "/nodes/pve/qemu/9001/clone":
		f.cloned = map[string]string{}
		for k := range r.PostForm {
			f.cloned[k] = r.PostForm.Get(k)
		}
		f.guests = append(f.guests, Guest{VMID: 8001, Name: f.cloned["name"], Pool: f.cloned["pool"], Status: "stopped"})
		f.reply(w, "UPID:pve:0001:clone")
	case strings.HasPrefix(p, "/nodes/pve/tasks/") && strings.HasSuffix(p, "/status"):
		f.reply(w, map[string]string{"status": "stopped", "exitstatus": "OK"})
	case r.Method == http.MethodPut && p == "/nodes/pve/qemu/8001/config":
		f.config = map[string]string{}
		for k := range r.PostForm {
			f.config[k] = r.PostForm.Get(k)
		}
		f.reply(w, nil)
	case r.Method == http.MethodPost && p == "/nodes/pve/storage/local/upload":
		f.reply(w, "UPID:pve:0002:upload")
	case p == "/nodes/pve/status":
		f.reply(w, map[string]interface{}{"cpu": 0.25, "cpuinfo": map[string]int{"cpus": 8},
			"memory": map[string]int64{"total": 16 << 30, "used": 6 << 30}, "loadavg": []string{"0.42", "0.30", "0.20"},
			"uptime": 3600, "pveversion": "pve-manager/9.2.24/0123abcd"})
	case p == "/nodes/pve/storage/local-lvm/status":
		f.reply(w, map[string]interface{}{"type": "lvmthin", "used": 100 << 30, "total": 400 << 30})
	case p == "/nodes/pve/tasks":
		f.reply(w, []map[string]interface{}{{"type": "qmclone", "id": "9001", "user": "vmfactory@pve!lanceur", "status": "OK", "starttime": 1700000000}})
	case p == "/nodes/pve/qemu/8002/agent/network-get-interfaces":
		f.reply(w, map[string]interface{}{"result": []map[string]interface{}{
			{"name": "lo", "ip-addresses": []map[string]string{{"ip-address": "127.0.0.1", "ip-address-type": "ipv4"}}},
			{"name": "eth0", "ip-addresses": []map[string]string{{"ip-address": "192.0.2.50", "ip-address-type": "ipv4"}, {"ip-address": "fe80::1", "ip-address-type": "ipv6"}}},
		}})
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func (f *fakePVE) client(t *testing.T, fingerprint string) *Client {
	cfg, err := LoadConfig(writeConfig(t, exampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = f.srv.URL
	cfg.Fingerprint = fingerprint
	c := New(cfg)
	c.Wait = time.Millisecond
	return c
}

func (f *fakePVE) realFingerprint() string {
	return Fingerprint(f.srv.Certificate().Raw)
}

func TestFingerprintPinning(t *testing.T) {
	f := newFake(t)
	// Sans empreinte : refus, et l'empreinte du serveur est affichée pour être recopiée
	_, err := f.client(t, "").Version()
	if err == nil || !strings.Contains(err.Error(), f.realFingerprint()) {
		t.Fatalf("sans empreinte, refus attendu avec l'empreinte du serveur ; obtenu : %v", err)
	}
	// Mauvaise empreinte : refus
	if _, err := f.client(t, "AA:BB:CC").Version(); err == nil {
		t.Fatal("mauvaise empreinte acceptée")
	}
	// Bonne empreinte, écrite en minuscules : accepté
	v, err := f.client(t, strings.ToLower(f.realFingerprint())).Version()
	if err != nil || v != "9.1.2" {
		t.Fatalf("bonne empreinte refusée : %v %q", err, v)
	}
}

func TestCloneAndConfigure(t *testing.T) {
	f := newFake(t)
	c := f.client(t, f.realFingerprint())

	id, err := c.CloneFree(9001, "vmf-essai1")
	if err != nil {
		t.Fatal(err)
	}
	if id != 8001 { // 8000 est déjà pris dans la plage
		t.Fatalf("numéro %d, 8001 attendu", id)
	}
	want := map[string]string{"newid": "8001", "name": "vmf-essai1", "pool": "vmfactory", "full": "0"}
	for k, v := range want {
		if f.cloned[k] != v {
			t.Errorf("clonage : %s = %q, %q attendu (clone LIÉ, dans le pool)", k, f.cloned[k], v)
		}
	}
	if err := c.UploadISO(ISOName(id), []byte("iso")); err != nil {
		t.Fatal(err)
	}
	net0, err := c.NetValue("e1000", plan.NIC{Kind: "internal", Net: "lan_server"})
	if err != nil || net0 != "e1000,bridge=vmbr101" {
		t.Fatalf("carte lan_server : %q %v", net0, err)
	}
	if err := c.SetConfig(id, map[string][]string{"net0": {net0}, "ide2": {c.ISOVolume(ISOName(id)) + ",media=cdrom"}}); err != nil {
		t.Fatal(err)
	}
	if f.config["ide2"] != "local:iso/vmf-8001-labcfg.iso,media=cdrom" {
		t.Errorf("CD : %q", f.config["ide2"])
	}
	if f.badAuth {
		t.Error("jeton mal transmis")
	}
}

func TestGuardRails(t *testing.T) {
	f := newFake(t)
	c := f.client(t, f.realFingerprint())
	// Une VM hors plage ou hors pool ne doit jamais être modifiée ni supprimée
	if err := c.Destroy(100); err == nil || !strings.Contains(err.Error(), "refusé") {
		t.Fatalf("VM 100 (hors plage) : refus attendu, obtenu %v", err)
	}
	if err := c.Start(9001); err == nil { // un modèle n'est pas une VM créée
		t.Fatal("démarrage d'un modèle accepté")
	}
	if err := c.DeleteISO("debian-13.iso"); err == nil {
		t.Fatal("suppression d'une ISO étrangère à VM Factory acceptée")
	}
	if _, err := c.CloneFree(8000, "x"); err == nil { // 8000 n'est pas un modèle
		t.Fatal("clonage d'une VM qui n'est pas un modèle accepté")
	}
	if _, err := c.NetValue("e1000", plan.NIC{Kind: "internal", Net: "lan_dmz"}); err == nil {
		t.Fatal("réseau sans pont configuré accepté")
	}
	for _, call := range f.calls {
		if strings.Contains(call, "/qemu/100") || strings.HasPrefix(call, "DELETE") {
			t.Errorf("appel interdit envoyé : %s", call)
		}
	}
}

// Le plan réseau accepte l'hyperviseur « proxmox » et produit le même CD que pour VirtualBox.
func TestPlanProxmox(t *testing.T) {
	cat := model.Catalog{Templates: []model.Template{{
		ID: "essai", OS: "linux", Role: "endpoint", User: "user", Password: "P@ssw0rd",
		HW: model.Hardware{CPUs: 1, MemoryMB: 1024, NICModel: "e1000", MaxNICs: 1},
	}}, Account: model.Account{User: "user", Password: "P@ssw0rd"}}
	req := model.LabRequest{Name: plan.EnvPrefix + "proxmox", Hypervisor: "proxmox", ShortNets: true,
		VMs: []model.VMRequest{{Name: "essai1", Template: "essai"}}}
	lab, err := plan.Resolve(cat, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := lab.VMs[0]
	if v.DisplayName != "vmf-essai1" || len(v.NICs) != 1 || v.NICs[0].Kind != "nat" {
		t.Fatalf("plan inattendu : %s %+v", v.DisplayName, v.NICs)
	}
	for _, f := range []string{"lab.json", "lab.env"} {
		if len(v.ConfigFiles[f]) == 0 {
			t.Errorf("%s absent du CD", f)
		}
	}
	req.Hypervisor = "hyperv"
	if _, err := plan.Resolve(cat, req, nil); err == nil {
		t.Error("hyperviseur inconnu accepté")
	}
}

func TestFixLatin1(t *testing.T) {
	for in, want := range map[string]string{
		"RÃ©seau, fonctionnalitÃ© demandÃ©e": "Réseau, fonctionnalité demandée", // texte mal décodé : réparé
		"Réseau, fonctionnalité demandée":    "Réseau, fonctionnalité demandée", // déjà correct : inchangé
		"ascii seulement":                    "ascii seulement",
	} {
		if got := fixLatin1(in); got != want {
			t.Errorf("fixLatin1(%q) = %q, %q attendu", in, got, want)
		}
	}
}

// Lectures du tableau de bord (étape 2a) : état du nœud, stockage, tâches, adresses des VM du pool.
func TestDashboardReads(t *testing.T) {
	f := newFake(t)
	c := f.client(t, f.realFingerprint())
	if c.Config().VMStorage != "local-lvm" || c.Config().Name != "pve" {
		t.Fatalf("valeurs par défaut de nom / vm_storage incorrectes : %+v", c.Config())
	}
	n, err := c.NodeStatus()
	if err != nil {
		t.Fatal(err)
	}
	if n.CPUs != 8 || n.MemTotal != 16<<30 || n.Load1 != "0.42" || n.Version != "9.2.24" {
		t.Fatalf("état du nœud mal lu : %+v", n)
	}
	s, err := c.StorageStatus()
	if err != nil || s.Type != "lvmthin" || s.Total != 400<<30 || s.Name != "local-lvm" {
		t.Fatalf("stockage mal lu : %+v (%v)", s, err)
	}
	tasks, err := c.Tasks(5)
	if err != nil || len(tasks) != 1 || tasks[0].Type != "qmclone" || tasks[0].Start != 1700000000 {
		t.Fatalf("tâches mal lues : %+v (%v)", tasks, err)
	}
	guests := []Guest{
		{VMID: 100, Name: "service-perso", Status: "running"},                               // hors pool : jamais interrogée
		{VMID: 8002, Name: "vmf-web", Pool: "vmfactory", Status: "running"},                 // agent qui répond
		{VMID: 8003, Name: "vmf-lente", Pool: "vmfactory", Status: "running"},               // agent absent (501)
		{VMID: 9001, Name: "vmf-debian", Pool: "vmfactory", Template: 1, Status: "stopped"}, // modèle
	}
	ips, _ := c.PoolIPs(guests, 2*time.Second)
	if len(ips) != 1 || len(ips[8002]) != 1 || ips[8002][0] != "192.0.2.50" {
		t.Fatalf("adresses incorrectes : %v", ips)
	}
	for _, call := range f.calls {
		if strings.Contains(call, "/qemu/100/") {
			t.Fatalf("une VM hors pool a été interrogée : %s", call)
		}
	}
}

// Un ancien fichier sans compte_modele garde « labo » (ses modèles ont ce compte) ; un fichier écrit par la page
// le précise toujours ; un serveur découvert sans valeur prend « user » (édition grand public).
func TestModelUserDefault(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "ancien.toml")
	body := "url = \"https://192.0.2.10:8006\"\nnode = \"pve\"\npool = \"vmfactory\"\niso_storage = \"local\"\n" +
		"token_id = \"vmfactory@pve!lanceur\"\ntoken_secret = \"x\"\nfingerprint = \"AA\"\nwan_bridge = \"vmbr0\"\n" +
		"vmid_min = 8000\nvmid_max = 8999\n"
	if err := os.WriteFile(old, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadConfig(old); err != nil || c.ModelUser != "labo" {
		t.Fatalf("ancien fichier : %q %v", c.ModelUser, err)
	}
	var c Config
	c.SetDefaults()
	if c.ModelUser != "user" {
		t.Fatalf("défaut : %q", c.ModelUser)
	}
}

// Le script de préparation (méthode manuelle) et la page (méthode automatique) doivent poser les MÊMES droits.
func TestScriptMatchesLevels(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "tools", "proxmox", "preparer-vmfactory.sh"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	i := strings.Index(script, "\nPRIVS=\"")
	if i < 0 {
		t.Fatal("PRIVS absent du script")
	}
	line := script[i+8:]
	line = line[:strings.Index(line, "\"")]
	got := strings.Fields(line)
	sort.Strings(got)
	want := append([]string(nil), VMPrivs...)
	sort.Strings(want)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("droits du rôle différents :\nscript : %v\npage   : %v", got, want)
	}
	for _, a := range ACLPlan("root", "$POOL", "$VM_STORE", "$ISO_STORE") {
		if !strings.Contains(script, `echo "`+a.Path+" "+a.Role+`"`) {
			t.Errorf("le script ne pose pas %s %s", a.Path, a.Role)
		}
	}
	for _, l := range Levels {
		if !strings.Contains(script, l+")") {
			t.Errorf("niveau %s inconnu du script", l)
		}
	}
}

// Calcul des droits à partir de /access/permissions, pour chaque niveau.
func TestComputeRights(t *testing.T) {
	role := map[string][]string{"PVEAuditor": {"Sys.Audit", "VM.Audit", "Datastore.Audit", "Pool.Audit"},
		RoleVMs: VMPrivs, RoleISO: {"Datastore.Allocate"},
		"Administrator": append(append([]string(nil), VMPrivs...), "Permissions.Modify", "Sys.Modify")}
	for _, level := range Levels {
		perms := map[string]map[string]int{}
		for _, a := range ACLPlan(level, "vmfactory", "local-lvm", "local") {
			if perms[a.Path] == nil {
				perms[a.Path] = map[string]int{}
			}
			for _, p := range role[a.Role] {
				perms[a.Path][p] = 1
			}
		}
		r := ComputeRights(perms, "vmfactory", "local-lvm", "local")
		if r.Level != level {
			t.Errorf("niveau %s lu comme %q (%+v)", level, r.Level, r)
		}
		if LevelIndex(level) >= 1 && !(r.Power && r.Delete && r.ISOUpload && r.Create) {
			t.Errorf("niveau %s : actions incomplètes (%+v)", level, r)
		}
	}
	// Ancien jeton principal (avant 2d.9) : lecture des nœuds seulement + pool -> pas d'audit, VM oui
	old := map[string]map[string]int{"/nodes": {"Sys.Audit": 1}, "/pool/vmfactory": {"VM.Clone": 1, "VM.Allocate": 1, "VM.PowerMgmt": 1}}
	if r := ComputeRights(old, "vmfactory", "", ""); r.Audit || !r.VMs || r.Update || r.Level != "" {
		t.Errorf("ancien jeton : %+v", r)
	}
	// Compte personnel sur un Proxmox qu'on n'administre pas : droits donnés SANS propagation (valeur 0) sur le pool,
	// pas de Sys.Audit ni d'envoi d'ISO. Les 0 comptent sur le chemin lui-même (bug corrigé en 2g.9).
	perso := map[string]map[string]int{
		"/pool/perso":           {"VM.Clone": 0, "VM.Allocate": 0, "VM.PowerMgmt": 0, "VM.GuestAgent.Unrestricted": 0, "VM.Snapshot": 0, "VM.Backup": 0},
		"/storage/disques":      {"Datastore.AllocateSpace": 0},
		"/storage/iso":          {"Datastore.AllocateSpace": 0},
		"/pool/autre":           {"VM.Allocate": 1},
		"/sdn/zones/zone-perso": {"SDN.Use": 0},
	}
	r := ComputeRights(perso, "perso", "disques", "iso")
	if r.Audit || !r.VMs || !r.Power || !r.Delete || !r.Update || !r.BackupPool || r.ISOUpload || !r.AgentWrite || !r.Create || r.Level != "" {
		t.Errorf("compte personnel : %+v", r)
	}
	// Un droit non propagé (0) sur un parent ne vaut pas pour ses enfants
	if has(map[string]map[string]int{"/vms": {"VM.Allocate": 0}}, "/vms/100", "VM.Allocate") {
		t.Error("droit non propagé appliqué à un enfant")
	}
	if !has(map[string]map[string]int{"/vms": {"VM.Allocate": 1}}, "/vms/100", "VM.Allocate") {
		t.Error("droit propagé non appliqué à un enfant")
	}
}

// vm_adoptees : lu, réécrit, et pris en compte par InScope.
func TestAdoptedConfig(t *testing.T) {
	var c Config
	if err := c.set("vm_adoptees", "320, 346", true); err != nil || len(c.Adopted) != 2 {
		t.Fatalf("lecture : %v %v", err, c.Adopted)
	}
	c.VMIDMin, c.VMIDMax = 1600, 1699
	if !c.InScope(346) || !c.InScope(1600) || c.InScope(347) {
		t.Fatalf("InScope : %v", c.Adopted)
	}
	if err := c.set("vm_adoptees", "abc", true); err == nil {
		t.Fatal("numéro invalide accepté")
	}
}

// Les scripts lancés par l'agent invité ne contiennent que de l'ASCII : des accents ont bloqué le canal entre
// Proxmox VE 9.2 et l'agent (17/12).
func TestAgentScriptsASCII(t *testing.T) {
	for name, sc := range map[string]string{"vérification": checkScript, "mise à jour": upgradeScript,
		"lancement": startUpgradeScript("vmf-maj-1"), "état": statusScript} {
		for i, r := range sc {
			if r > 127 {
				t.Errorf("script %s : caractère non ASCII %q à la position %d", name, r, i)
				break
			}
		}
	}
}
