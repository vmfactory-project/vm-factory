package serveur

import (
	"encoding/json"
	"io"
	"log"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/fauxpve"
	"vmfactory/launcher/internal/pve"
)

// TestInternalNetworks : réseaux internes reliés à des ponts existants, contrôles du réglage, création de VM sur un
// réseau interne (adresse fixe automatique notée dans la VM, adresse suivante pour la VM d'après, DHCP sans serveur).
func TestInternalNetworks(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.Lag, fake.AgentIP, fake.AgentDone = 0, 0, 0
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!demo", TokenSecret: "00000000-0000-0000-0000-000000000000",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	cfg.SetDefaults()
	file := filepath.Join(dir, "serveurs", "demo.toml")
	if err := pve.WriteConfig(file, cfg); err != nil {
		t.Fatal(err)
	}
	acc, _ := OpenAccounts(dir)
	jobs := NewJobs()
	jobs.Poll, jobs.AgentWait = 5*time.Millisecond, 5*time.Second
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: jobs, Version: "test", DataDir: dir, NoLogin: true,
		Servers: []Proxmox{{ID: "demo", Client: pve.New(cfg)}}}
	h := s.Handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Ponts visibles (avec leur commentaire)
	w := call("POST", "/api/serveurs/ponts", `{"srv":"demo"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"nom":"lab1","commentaire":"Réseau a (labo)"`) {
		t.Fatalf("ponts : %d %s", w.Code, w.Body.String())
	}
	// Réglages refusés
	nets := func(lan1, cidr1 string) string {
		return `{"srv":"demo","reseaux":[{"nom":"lan_server","pont":"` + lan1 + `","cidr":"` + cidr1 + `","passerelle":"10.10.10.1"},` +
			`{"nom":"lan_client","pont":"lab2","cidr":"10.10.20.0/24","passerelle":"10.10.20.1"},{"nom":"lan_dmz","pont":"","cidr":"","passerelle":""}]}`
	}
	for _, bad := range []string{nets("vmbr0", "10.10.10.0/24"), nets("lab2", "10.10.10.0/24"), nets("lab1", "10.10.0.0/16"),
		nets("lab1", "10.10.10.5/24"), nets("lab 1", "10.10.10.0/24")} {
		if w := call("POST", "/api/serveurs/reseaux", bad); w.Code != 400 {
			t.Fatalf("réglage accepté : %s → %d", bad, w.Code)
		}
	}
	if w := call("POST", "/api/serveurs/reseaux", nets("lab1", "10.10.10.0/24")); w.Code != 200 {
		t.Fatalf("réglage : %d %s", w.Code, w.Body.String())
	}
	back, err := pve.LoadConfig(file)
	if err != nil || back.Bridges["lan_server"] != "lab1" || back.Bridges["lan_client"] != "lab2" || back.Bridges["lan_dmz"] != "" {
		t.Fatalf("réglage non gardé : %+v %v", back.Bridges, err)
	}
	var d struct {
		Nets []netRow `json:"reseaux"`
	}
	_ = json.Unmarshal(call("GET", "/api/tableau?srv=demo", "").Body.Bytes(), &d)
	if len(d.Nets) != 3 || d.Nets[0].Bridge != "lab1" || d.Nets[2].CIDR != "10.10.30.0/24" {
		t.Fatalf("tableau : %+v", d.Nets)
	}

	create := func(body string) Job {
		w := call("POST", "/api/vm/creer", body)
		if w.Code != 200 {
			t.Fatalf("création : %d %s", w.Code, w.Body.String())
		}
		var j Job
		_ = json.Unmarshal(w.Body.Bytes(), &j)
		for i := 0; i < 1000; i++ {
			for _, x := range s.Jobs.Snapshot("demo") {
				if x.ID == j.ID && x.State != "en_cours" {
					return x
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("création : pas terminée")
		return Job{}
	}
	form := func(name, extra string) string {
		return `{"srv":"demo","modele":9001,"nom":"` + name + `","cpu":1,"memoire":1,"compte":"alex","domaine":"maison.internal","motDePasse":"exemple"` + extra + `}`
	}
	a := create(form("srv-a", `,"reseau":"lan_server","adresse":"auto"`))
	if a.State != "ok" || fake.Conf(a.VMID, "net0") != "e1000,bridge=lab1" || !strings.Contains(fake.Conf(a.VMID, "description"), "vmf-ip: lan_server 10.10.10.10") {
		t.Fatalf("1re VM : %+v net0=%q note=%q", a, fake.Conf(a.VMID, "net0"), fake.Conf(a.VMID, "description"))
	}
	b := create(form("srv-b", `,"reseau":"lan_server","adresse":"auto"`))
	if b.State != "ok" || !strings.Contains(fake.Conf(b.VMID, "description"), "10.10.10.11") {
		t.Fatalf("2e VM (adresse suivante attendue) : %+v %q", b, fake.Conf(b.VMID, "description"))
	}
	// Adresse fixe déjà prise : refus immédiat ; DHCP sans serveur : VM créée sans adresse fixe ni note
	if w := call("POST", "/api/vm/creer", form("srv-c", `,"reseau":"lan_server","adresse":"fixe","ip":"10.10.10.10"`)); w.Code != 400 || !strings.Contains(w.Body.String(), "déjà utilisée") {
		t.Fatalf("adresse prise acceptée : %d %s", w.Code, w.Body.String())
	}
	c := create(form("cli-d", `,"reseau":"lan_client","adresse":"dhcp"`))
	if c.State != "ok" || fake.Conf(c.VMID, "net0") != "e1000,bridge=lab2" || fake.Conf(c.VMID, "description") != "" {
		t.Fatalf("VM en DHCP : %+v %q", c, fake.Conf(c.VMID, "description"))
	}
	// Réseau non relié (lan_dmz) : refus
	if w := call("POST", "/api/vm/creer", form("dmz-e", `,"reseau":"lan_dmz","adresse":"auto"`)); w.Code != 400 {
		t.Fatalf("réseau non relié accepté : %d", w.Code)
	}
	// Réseau de la box : inchangé
	e := create(form("box-f", ""))
	if e.State != "ok" || fake.Conf(e.VMID, "net0") != "e1000,bridge=vmbr0" {
		t.Fatalf("VM sur la box : %+v %q", e, fake.Conf(e.VMID, "net0"))
	}
}

// TestLabCDInternal : réglages d'une VM sur un réseau interne (adresse fixe et passerelle du réseau, ou DHCP).
func TestLabCDInternal(t *testing.T) {
	cfg := pve.Config{Addressing: map[string]string{"lan_server": "172.20.5.0/24 172.20.5.254"}}
	r := CreateRequest{Name: "srv-a", CPUs: 1, MemGB: 1, User: "alex", Password: "exemple", Domain: "maison.internal",
		Network: "lan_server", AddrMode: "auto", reserved: map[string][]string{"lan_server": {"172.20.5.10"}}}
	v, _, err := labCD(r, "debian", "user", cfg.PlanSubnets())
	if err != nil {
		t.Fatal(err)
	}
	env := string(v.ConfigFiles["lab.env"])
	for _, want := range []string{"LAB_NET_MODE='static'", "LAB_IP='172.20.5.11'", "LAB_GATEWAY='172.20.5.254'", "LAB_PREFIX='24'"} {
		if !strings.Contains(env, want) {
			t.Fatalf("%s absent de lab.env :\n%s", want, env)
		}
	}
	r.AddrMode = "dhcp"
	v, _, err = labCD(r, "debian", "user", cfg.PlanSubnets())
	if err != nil || !strings.Contains(string(v.ConfigFiles["lab.env"]), "LAB_NET_MODE='dhcp'") {
		t.Fatalf("DHCP : %v\n%s", err, v.ConfigFiles["lab.env"])
	}
}

// TestCreateStoppedVM : VM éteinte à la main pendant la création → la création s'arrête aussitôt (pas au bout du
// délai d'attente) et la VM redevient supprimable.
func TestCreateStoppedVM(t *testing.T) {
	for _, del := range []bool{false, true} {
		createInterrupted(t, del)
	}
}

func createInterrupted(t *testing.T, del bool) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.Lag, fake.AgentIP, fake.AgentDone = 0, 0, time.Hour // l'agent VM Factory ne finit jamais
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!demo", TokenSecret: "00000000-0000-0000-0000-000000000000",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	jobs := NewJobs()
	jobs.Poll, jobs.AgentWait = 10*time.Millisecond, time.Hour
	p := Proxmox{ID: "demo", Client: pve.New(cfg)}
	job, err := jobs.Create(p, "admin", CreateRequest{Server: "demo", Template: 9001, Name: "arret", CPUs: 1, MemGB: 1,
		User: "alex", Domain: "maison.internal", Password: "exemple"})
	if err != nil {
		t.Fatal(err)
	}
	var res Job
	for i := 0; i < 500 && res.State == ""; i++ {
		for _, x := range jobs.Snapshot("demo") {
			if x.ID == job.ID {
				if x.VMID != 0 && strings.Contains(x.Step, "agent VM Factory") {
					fake.PowerOff(x.VMID)
					if del {
						fake.Remove(x.VMID)
					}
				}
				if x.State != "en_cours" {
					res = x
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	want := map[bool]string{false: "arrêtée pendant la création", true: "supprimée pendant la création"}[del]
	if res.State != "echec" || !strings.Contains(res.Message, want) {
		t.Fatalf("création non interrompue : %+v", res)
	}
	if jobs.Busy("demo")[res.VMID] {
		t.Fatal("VM toujours marquée occupée")
	}
}
