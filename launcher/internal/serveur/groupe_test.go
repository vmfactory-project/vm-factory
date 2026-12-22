package serveur

import (
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/fauxpve"
	"vmfactory/launcher/internal/pve"
)

func TestGroupNames(t *testing.T) {
	used := map[string]bool{"web-2": true, "srv05": true}
	for _, c := range []struct {
		base string
		n    int
		want string
	}{{"web", 3, "web-1 web-3 web-4"}, {"srv04", 3, "srv04 srv06 srv07"}, {"vm-9", 2, "vm-9 vm-10"}, {"serveur-interne", 2, ""}, {"abcdefghijklm-9", 2, ""}} {
		got, err := groupNames(c.base, c.n, func(s string) bool { return used[s] })
		if strings.Join(got, " ") != c.want || (c.want == "") != (err != nil) {
			t.Errorf("%s x%d : %v %v", c.base, c.n, got, err)
		}
	}
}

func TestNextFreeIP(t *testing.T) {
	if ip, err := nextFreeIP("10.10.10.20", "10.10.10.0/24", []string{"10.10.10.21"}); err != nil || ip != "10.10.10.22" {
		t.Errorf("%s %v", ip, err)
	}
	if _, err := nextFreeIP("10.10.10.254", "10.10.10.0/24", nil); err == nil {
		t.Error("adresse de diffusion donnée")
	}
}

// TestCreateGroup : plusieurs VM en une demande (3 à la fois, adresses toutes différentes, même avec une seconde demande
// avant la fin de la première), annulation de celles en attente, refus de tout si une seule est impossible.
func TestCreateGroup(t *testing.T) {
	const id, secret = "vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000"
	fake := fauxpve.New(id, secret)
	fake.Lag, fake.AgentIP, fake.AgentDone = 0, 0, 0
	fake.AddGuest(fauxpve.VM{VMID: 9004, Name: "vmf-alma", Pool: "vmfactory", Template: 1, Status: "stopped"})
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: id, TokenSecret: secret, Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8099,
		PfSenses: map[int]pve.PfSense{8001: {WAN: "vmbr0", Ifaces: []pve.PfIface{{Bridge: "lab1", CIDR: "10.10.10.0/24", IP: "10.10.10.1"}}}}}
	jobs := NewJobs()
	jobs.Poll = 5 * time.Millisecond
	p := Proxmox{ID: "demo", Client: pve.New(cfg)}
	req := func(name string, n, tmpl int, mode, ip string) CreateRequest {
		return CreateRequest{Server: "demo", Template: tmpl, Name: name, Count: n, CPUs: 1, MemGB: 1, User: "alex", Domain: "vmf.internal",
			Password: "exemple", Network: "lab1", AddrMode: mode, IP: ip}
	}
	fake.AddGuest(fauxpve.VM{VMID: 8001, Name: "vmf-pf", Pool: "vmfactory", Status: "running"})
	if _, err := jobs.Create(p, "a", req("web", MaxGroup+1, 9001, "auto", "")); err == nil {
		t.Fatal("trop de VM acceptées")
	}
	if _, err := jobs.Create(p, "a", req("web", 5, 9001, "fixe", "10.10.10.252")); err == nil || len(jobs.Snapshot("demo")) != 0 {
		t.Fatalf("plus assez d'adresses : rien ne doit être lancé (%v)", err)
	}
	if _, err := jobs.Create(p, "a", req("web", 4, 9001, "auto", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Create(p, "a", req("web", 3, 9004, "fixe", "10.10.10.40")); err != nil { // à la suite : web-5 à web-7
		t.Fatal(err)
	}
	end := time.Now().Add(20 * time.Second)
	most := 0
	for {
		n, active := 0, 0
		for _, x := range jobs.Snapshot("demo") {
			if x.State == "en_cours" {
				n++
				if !x.Waiting {
					active++
				}
			}
		}
		if active > most {
			most = active
		}
		if n == 0 || time.Now().After(end) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if most > groupParallel {
		t.Errorf("%d créations en même temps", most)
	}
	ips, names := map[string]bool{}, map[string]bool{}
	for _, x := range jobs.Snapshot("demo") {
		if x.State != "ok" {
			t.Fatalf("%+v", x)
		}
		ip := x.Message[strings.LastIndex(x.Message, "@")+1:]
		if ips[ip] || names[x.Name] {
			t.Errorf("adresse ou nom en double : %s %s", ip, x.Name)
		}
		ips[ip], names[x.Name] = true, true
		card := "e1000,bridge=lab1"
		if x.Name > "vmf-web-4" { // modèle AlmaLinux
			card = "virtio,bridge=lab1"
		}
		if got := fake.Conf(x.VMID, "net0"); got != card {
			t.Errorf("%s : net0 = %s", x.Name, got)
		}
	}
	if len(names) != 7 || !names["vmf-web-7"] || !ips["10.10.10.40"] || !ips["10.10.10.42"] {
		t.Errorf("%v %v", names, ips)
	}

	fake.AgentDone = time.Hour // créations qui ne finissent pas : les suivantes restent en attente
	if _, err := jobs.Create(p, "a", req("bis", 5, 9001, "auto", "")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	for _, x := range jobs.Snapshot("demo") { // dans l'ordre : les trois premières commencent
		if strings.HasPrefix(x.Name, "vmf-bis-") && x.State == "en_cours" && x.Waiting != (x.Name > "vmf-bis-3") {
			t.Errorf("ordre : %+v", x)
		}
	}
	if n := jobs.CancelWaiting("autre", 0); n != 0 {
		t.Errorf("annulé sur un autre serveur : %d", n)
	}
	if n := jobs.CancelWaiting("demo", 0); n != 2 {
		t.Errorf("%d annulée(s), 2 attendues", n)
	}
}
