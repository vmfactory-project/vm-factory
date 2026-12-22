package serveur

import (
	"encoding/json"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/fauxpve"
	"vmfactory/launcher/internal/pve"
)

// TestPfSense : plusieurs pfSense (par CD, puis par l'agent invité pour un compte sans envoi d'ISO), réseau partagé
// entre deux pfSense, garde-fous (adresse, réseau, DHCP), onglets du tableau de bord, VM derrière un pfSense choisi.
func TestPfSense(t *testing.T) {
	for _, level := range []string{"", "perso"} {
		t.Run("niveau-"+level, func(t *testing.T) { pfsenseCase(t, level) })
	}
}

func pfsenseCase(t *testing.T, level string) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.Lag, fake.AgentIP, fake.AgentDone = 0, 0, 0
	// modèle dont l'agent écrit le profil réseau trop tard : adresse DHCP du profil d'origine jusqu'au redémarrage
	// (les VM en adresse fixe doivent être redémarrées une fois et finir avec LEUR adresse)
	fake.NetNeedsReboot = level == ""
	if level != "" {
		fake.SetLevel(level)
	}
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	proj := t.TempDir() // dossier du projet : l'agent Linux y est lu pour la création par l'agent invité
	_ = os.MkdirAll(filepath.Join(proj, "agents", "linux"), 0o755)
	_ = os.WriteFile(filepath.Join(proj, "agents", "linux", "lab-init.sh"), []byte("#!/bin/bash\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(proj, "tools", "model"), 0o755)
	_ = os.WriteFile(filepath.Join(proj, "tools", "model", "preparer.sh"), []byte("#!/bin/bash\n"), 0o644)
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
		ProjectDir: proj, Servers: []Proxmox{{ID: "demo", Client: pve.New(cfg)}}}
	h := s.Handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	wait := func(w *httptest.ResponseRecorder) Job {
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
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("création : pas terminée")
		return Job{}
	}
	pf := func(name, wan, cartes string) string {
		return `{"srv":"demo","modele":9002,"nom":"` + name + `","cpu":2,"memoire":1,"domaine":"maison.internal","motDePasse":"exemple",` +
			`"pf_wan":"` + wan + `","pf_cartes":[` + cartes + `]}`
	}
	card := func(bridge, cidr, ip, dhcp string) string {
		return `{"pont":"` + bridge + `","cidr":"` + cidr + `","ip":"` + ip + `","dhcp":"` + dhcp + `"}`
	}
	refuse := func(body, want string) {
		t.Helper()
		if w := call("POST", "/api/vm/creer", body); w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("attendu un refus « %s » : %d %s", want, w.Code, w.Body.String())
		}
	}
	// Garde-fous d'un premier pfSense
	refuse(pf("pfa", "", ""), "au moins une carte")
	refuse(pf("pfa", "", card("vmbr0", "10.10.10.0/24", "10.10.10.1", "")), "pont du WAN")
	refuse(pf("pfa", "", card("lab1", "10.10.10.0/24", "10.10.10.1", "")+","+card("lab1", "10.10.20.0/24", "10.10.20.1", "")), "autre carte")
	refuse(pf("pfa", "", card("lab1", "10.10.10.5/24", "10.10.10.1", "")), "adresse du réseau")
	refuse(pf("pfa", "", card("lab1", "10.10.10.0/24", "10.10.10.1", "10.10.30.5-10.10.30.9")), "plage DHCP")

	a := wait(call("POST", "/api/vm/creer", pf("pfa", "", card("lab1", "10.10.10.0/24", "10.10.10.1", "")+","+
		card("lab2", "10.10.20.0/24", "10.10.20.1", "10.10.20.100-10.10.20.199"))))
	if a.State != "ok" || !strings.Contains(a.Message, "https://10.10.10.1") {
		t.Fatalf("pfSense A : %+v", a)
	}
	for i, want := range []string{"vmbr0", "lab1", "lab2"} {
		if got := fake.Conf(a.VMID, "net"+string(rune('0'+i))); got != "e1000,bridge="+want {
			t.Fatalf("A : net%d = %q, attendu %s", i, got, want)
		}
	}
	if level == "perso" && len(fake.ISOs()) != 0 {
		t.Fatalf("CD utilisé sans droit d'envoi : %v", fake.ISOs())
	}
	// Deuxième pfSense partageant lab2 (réseau de transit), WAN derrière A (lab1)
	refuse(pf("pfb", "lab1", card("lab2", "10.10.20.0/24", "10.10.20.1", "")), "déjà celle de")
	refuse(pf("pfb", "lab1", card("lab2", "10.10.99.0/24", "10.10.99.1", "")), "même réseau obligatoire")
	refuse(pf("pfb", "lab1", card("lab2", "10.10.20.0/24", "10.10.20.2", "10.10.20.50-10.10.20.60")), "un seul serveur ou relais")
	refuse(pf("pfb", "lab1", card("lab2", "10.10.20.0/24", "10.10.20.150", "")), "plage DHCP de")
	b := wait(call("POST", "/api/vm/creer", pf("pfb", "lab1", card("lab2", "10.10.20.0/24", "10.10.20.2", "")+","+card("lab3", "10.10.30.0/24", "10.10.30.1", ""))))
	if b.State != "ok" || fake.Conf(b.VMID, "net0") != "e1000,bridge=lab1" {
		t.Fatalf("pfSense B : %+v %q", b, fake.Conf(b.VMID, "net0"))
	}
	back, _ := pve.LoadConfig(file)
	if len(back.PfSenses) != 2 || back.PfSenses[b.VMID].Ifaces[0].IP != "10.10.20.2" || back.PfSenses[a.VMID].Ifaces[1].DHCP == "" {
		t.Fatalf("pfSense non enregistrés : %+v", back.PfSenses)
	}
	// Nom lisible d'un pont
	if w := call("POST", "/api/serveurs/reseaux", `{"srv":"demo","pont":"lab2","nom":"transit"}`); w.Code != 200 {
		t.Fatalf("nom de pont : %d %s", w.Code, w.Body.String())
	}
	var d struct {
		Pf   []pfTab  `json:"pfsense"`
		Nets []netRow `json:"reseaux"`
	}
	_ = json.Unmarshal(call("GET", "/api/tableau?srv=demo", "").Body.Bytes(), &d)
	if len(d.Pf) != 2 || len(d.Pf[0].Shared) != 1 || d.Pf[0].Shared[0] != "lab2" {
		t.Fatalf("onglets : %+v", d.Pf)
	}
	var lab2 netRow
	for _, n := range d.Nets {
		if n.Bridge == "lab2" {
			lab2 = n
		}
	}
	if lab2.Label != "transit" || len(lab2.Routers) != 2 || lab2.CIDR != "10.10.20.0/24" {
		t.Fatalf("réseau lab2 : %+v", lab2)
	}
	// VM derrière un pfSense : passerelle à choisir sur un réseau partagé ; DHCP seulement là où il existe
	linux := func(name, net, gw, mode string) string {
		return `{"srv":"demo","modele":9001,"nom":"` + name + `","cpu":1,"memoire":1,"compte":"alex","domaine":"maison.internal","motDePasse":"exemple",` +
			`"reseau":"` + net + `","passerelle":"` + gw + `","adresse":"` + mode + `"}`
	}
	refuse(linux("srv-a", "lab2", "", "auto"), "passerelle")
	refuse(linux("srv-a", "vmbr1", "", "auto"), "aucun pfSense")
	refuse(linux("srv-a", "lab3", "", "dhcp"), "aucun serveur DHCP")
	v1 := wait(call("POST", "/api/vm/creer", linux("srv-a", "lab2", "10.10.20.2", "auto")))
	if v1.State != "ok" || !strings.Contains(v1.Message, "10.10.20.10") || fake.Conf(v1.VMID, "net0") != "e1000,bridge=lab2" || !strings.Contains(fake.Conf(v1.VMID, "description"), "vmf-ip: lab2 10.10.20.10") {
		t.Fatalf("VM derrière B : %+v %q %q", v1, fake.Conf(v1.VMID, "net0"), fake.Conf(v1.VMID, "description"))
	}
	if v2 := wait(call("POST", "/api/vm/creer", linux("cli-a", "lab2", "10.10.20.1", "dhcp"))); v2.State != "ok" {
		t.Fatalf("VM en DHCP derrière A : %+v", v2)
	}
	if v3 := wait(call("POST", "/api/vm/creer", linux("srv-b", "lab3", "", "auto"))); v3.State != "ok" || !strings.Contains(fake.Conf(v3.VMID, "description"), "10.10.30.10") {
		t.Fatalf("VM sur lab3 : %+v", v3)
	}
	// Serveur et relais DHCP d'un pfSense existant (2i.9)
	dh := func(vmid int, cartes string) string {
		return `{"srv":"demo","vmid":` + strconv.Itoa(vmid) + `,"cartes":[` + cartes + `]}`
	}
	refuseDH := func(body, want string) {
		t.Helper()
		if w := call("POST", "/api/serveurs/pfsense-dhcp", body); w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("DHCP : attendu un refus « %s » : %d %s", want, w.Code, w.Body.String())
		}
	}
	refuseDH(dh(a.VMID, `{"relais":"10.10.30.5"},{"dhcp":"10.10.20.100-10.10.20.199"}`), "en même temps")
	refuseDH(dh(a.VMID, `{"relais":"10.10.10.7"},{}`), "même réseau")
	refuseDH(dh(a.VMID, `{"dhcp":"10.10.10.50-10.10.10.60","relais":"10.10.30.5"},{}`), "pas les deux")
	refuseDH(dh(b.VMID, `{"relais":"10.10.10.50"},{}`), "un seul serveur ou relais")
	refuseDH(dh(b.VMID, `{}`), "2 cartes")
	if r := wait(call("POST", "/api/serveurs/pfsense-dhcp", dh(b.VMID, `{},{"relais":"10.10.10.50"}`))); r.State != "ok" || !strings.Contains(r.Message, "pfSense :") {
		t.Fatalf("relais sur B : %+v", r)
	}
	back, _ = pve.LoadConfig(file)
	if back.PfSenses[b.VMID].Ifaces[1].Relay != "10.10.10.50" || back.PfSenses[b.VMID].Ifaces[0].IP != "10.10.20.2" {
		t.Fatalf("relais non enregistré : %+v", back.PfSenses[b.VMID])
	}
	if level == "" { // CD vide dans le lecteur de B (sans réglage ni mot de passe), plus de CD de modification
		for _, n := range fake.ISOs() {
			if len(fake.ISOData(n)) != pfCDSize { // taille unique : sinon FreeBSD lit hors du CD après un échange
				t.Fatalf("CD %s : %d octets, attendu %d", n, len(fake.ISOData(n)), pfCDSize)
			}
			if strings.Contains(n, "-patch") || strings.Contains(string(fake.ISOData(n)), "LAB_ADMIN_PASSWORD") {
				t.Fatalf("CD resté sur le stockage : %s", n)
			}
		}
		if !strings.Contains(string(fake.ISOData("vmf-"+strconv.Itoa(a.VMID)+"-vide.iso")), "LISEZMOI") {
			t.Fatalf("pas de CD vide pour A : %v", fake.ISOs())
		}
		if !strings.Contains(fake.Conf(b.VMID, "ide2"), "vmf-"+strconv.Itoa(b.VMID)+"-vide.iso") && !strings.Contains(fake.CDROM(b.VMID), "-vide.iso") {
			t.Fatalf("pas de CD vide dans le lecteur de B : %q", fake.CDROM(b.VMID))
		}
	}
	if v4 := wait(call("POST", "/api/vm/creer", linux("cli-b", "lab3", "", "dhcp"))); v4.State != "ok" {
		t.Fatalf("VM en DHCP relayé sur lab3 : %+v", v4)
	}
	// Création d'un pfSense avec relais : mélange refusé, relais seul accepté et noté
	cardR := func(bridge, cidr, ip, relay string) string {
		return `{"pont":"` + bridge + `","cidr":"` + cidr + `","ip":"` + ip + `","relais":"` + relay + `"}`
	}
	refuse(pf("pfc", "", cardR("lab4", "10.10.40.0/24", "10.10.40.1", "10.10.10.50")+","+card("lab5", "10.10.50.0/24", "10.10.50.1", "10.10.50.100-10.10.50.199")), "en même temps")
	c := wait(call("POST", "/api/vm/creer", pf("pfc", "", cardR("lab4", "10.10.40.0/24", "10.10.40.1", "10.10.10.50"))))
	back, _ = pve.LoadConfig(file)
	if c.State != "ok" || back.PfSenses[c.VMID].Ifaces[0].Relay != "10.10.10.50" {
		t.Fatalf("pfSense C avec relais : %+v %+v", c, back.PfSenses[c.VMID])
	}
	// pfSense supprimé hors de VM Factory, puis nouveau pfSense qui reprend son numéro : ses cartes à lui
	fake.Remove(c.VMID)
	pd := wait(call("POST", "/api/vm/creer", pf("pfd", "", card("lab6", "10.10.60.0/24", "10.10.60.1", "")+","+card("lab7", "10.10.70.0/24", "10.10.70.1", ""))))
	back, _ = pve.LoadConfig(file)
	if pd.State != "ok" || pd.VMID != c.VMID || len(back.PfSenses[pd.VMID].Ifaces) != 2 || back.PfSenses[pd.VMID].Ifaces[0].Bridge != "lab6" {
		t.Fatalf("pfSense D (numéro repris) : %+v %+v", pd, back.PfSenses[pd.VMID])
	}
	// pfSense supprimé par VM Factory : oublié aussitôt
	if r := wait(call("POST", "/api/vm/action", `{"srv":"demo","vmid":`+strconv.Itoa(pd.VMID)+`,"action":"supprimer"}`)); r.State != "ok" {
		t.Fatalf("suppression de D : %+v", r)
	}
	back, _ = pve.LoadConfig(file)
	// VM en adresse fixe supprimée : son adresse redevient libre, et la VM qui reprend son numéro n'en hérite pas
	fixed := func(name string) string {
		return strings.TrimSuffix(linux(name, "lab2", "10.10.20.2", "fixe"), "}") + `,"ip":"10.10.20.77"}`
	}
	if level == "" {
		fake.LateWait = time.Hour // réseau sans DHCP : la fin de l'agent n'arrive pas, le redémarrage ne l'attend plus
	}
	applied := fake.NetApplied
	for i, name := range []string{"fixe-un", "fixe-deux"} {
		v := wait(call("POST", "/api/vm/creer", fixed(name)))
		if level == "" { // premier essai sans redémarrage, second avec nmcli en échec (redémarrage de secours)
			if done := fake.NetApplied > applied; done != (i == 0) {
				t.Fatalf("%s : adresse appliquée sans redémarrage = %v", name, done)
			}
			applied, fake.NmcliFails = fake.NetApplied, true
		}
		if v.State != "ok" || !strings.Contains(v.Message, "10.10.20.77") {
			t.Fatalf("%s en 10.10.20.77 (essai %d) : %+v", name, i+1, v)
		}
		ipCacheMu.Lock()
		ipCache["demo/"+strconv.Itoa(v.VMID)] = ipEntry{[]string{"10.10.20.77"}, time.Now(), ""} // vue par le tableau de bord
		ipCacheMu.Unlock()
		if w := call("POST", "/api/vm/creer", fixed("fixe-double")); w.Code == 200 {
			t.Fatalf("adresse d'une VM existante acceptée : %s", w.Body.String())
		}
		if r := wait(call("POST", "/api/vm/action", `{"srv":"demo","vmid":`+strconv.Itoa(v.VMID)+`,"action":"supprimer"}`)); r.State != "ok" {
			t.Fatalf("suppression : %+v", r)
		}
		ipCacheMu.Lock()
		_, still := ipCache["demo/"+strconv.Itoa(v.VMID)]
		ipCacheMu.Unlock()
		if still {
			t.Fatal("adresse d'une VM supprimée gardée en mémoire")
		}
	}
	for _, n := range fake.ISOs() {
		if strings.Contains(n, "vmf-"+strconv.Itoa(pd.VMID)+"-") {
			t.Fatalf("CD de D resté après sa suppression : %s", n)
		}
	}
	if _, still := back.PfSenses[pd.VMID]; still {
		t.Fatalf("pfSense D supprimé mais toujours noté : %+v", back.PfSenses)
	}
}

// TestLabRouterRelay : le relais DHCP demandé à la création est dans le config.xml de pfSense.
func TestLabRouterRelay(t *testing.T) {
	r := CreateRequest{Name: "pf", CPUs: 2, MemGB: 1, Password: "exemple", Domain: "maison.internal"}
	_, ifs, err := checkPf(pve.Config{}, nil, "vmbr0", []pve.PfIface{
		{Bridge: "lab1", CIDR: "10.10.10.0/24", IP: "10.10.10.1"},
		{Bridge: "lab2", CIDR: "10.10.20.0/24", IP: "10.10.20.1", Relay: "10.10.10.5"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	subnets, _, _ := routerPlan(pve.Config{BridgeNames: map[string]string{"lab1": "Lan-Server"}}, nil, "vmbr0", ifs)
	v, _, err := labRouter(r, subnets)
	if err != nil {
		t.Fatal(err)
	}
	x := string(v.ConfigFiles["config.xml"])
	if !strings.Contains(x, "<descr>Lan_Server</descr>") || !strings.Contains(x, "<descr>lan2</descr>") {
		t.Fatalf("noms des interfaces absents du config.xml")
	}
	if !strings.Contains(x, "<dhcrelay>") || !strings.Contains(x, "<interface>opt1</interface>") || !strings.Contains(x, "<server>10.10.10.5</server>") {
		t.Fatalf("relais absent du config.xml")
	}
}

// TestLabRouterManyCards : plus de 3 cartes LAN (limite de Proxmox seulement : 31 cartes LAN).
func TestLabRouterManyCards(t *testing.T) {
	var ifs []pve.PfIface
	for i := 1; i <= 6; i++ {
		ifs = append(ifs, pve.PfIface{Bridge: "lab" + strconv.Itoa(i), CIDR: "10.10." + strconv.Itoa(i*10) + ".0/24", IP: "10.10." + strconv.Itoa(i*10) + ".1"})
	}
	subnets, _, err := routerPlan(pve.Config{}, nil, "vmbr0", ifs)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := labRouter(CreateRequest{Name: "pf", CPUs: 2, MemGB: 1, Password: "exemple"}, subnets)
	if err != nil {
		t.Fatal(err)
	}
	x := string(v.ConfigFiles["config.xml"])
	if !strings.Contains(x, "<opt5>") || !strings.Contains(x, "<if>em6</if>") || !strings.Contains(x, "10.10.60.1") {
		t.Fatalf("6e carte absente du config.xml")
	}
	for i := 7; i <= 32; i++ {
		ifs = append(ifs, pve.PfIface{Bridge: "lab" + strconv.Itoa(i), CIDR: "10.11." + strconv.Itoa(i) + ".0/24", IP: "10.11." + strconv.Itoa(i) + ".1"})
	}
	if _, _, err := routerPlan(pve.Config{}, nil, "vmbr0", ifs); err == nil || !strings.Contains(err.Error(), "31 cartes") {
		t.Fatalf("32 cartes LAN acceptées : %v", err)
	}
}

// TestPfDescr : noms des interfaces dans pfSense, tirés des noms lisibles des réseaux.
func TestPfDescr(t *testing.T) {
	used := map[string]bool{"WAN": true}
	for _, c := range [][2]string{{"Lan-Server", "Lan_Server"}, {"Réseau élèves", "Reseau_eleves"}, {"", "lan3"}, {"2024", "LAN_2024"},
		{"wan", "wan_2"}, {"lan server", "lan_server_2"}, {"--", "lan7"}, {"user", "LAN_user"}} {
		i := map[string]int{"": 2, "--": 6}[c[0]]
		if got := pfDescr(c[0], i, used); got != c[1] {
			t.Fatalf("pfDescr(%q) = %q, attendu %q", c[0], got, c[1])
		}
	}
}
