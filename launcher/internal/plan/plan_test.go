package plan

import (
	"encoding/base64"
	"encoding/xml"
	"strings"
	"testing"

	"vmfactory/launcher/internal/model"
)

func testCatalog() model.Catalog {
	hw := model.Hardware{CPUs: 2, MemoryMB: 2048, MaxNICs: 4}
	return model.Catalog{
		Network: model.NetPlan{Subnets: []model.Subnet{
			{Name: "lan_client", CIDR: "10.10.20.0/24", Gateway: "10.10.20.1"},
			{Name: "lan_server", CIDR: "10.10.10.0/24", Gateway: "10.10.10.1"},
			{Name: "lan_dmz", CIDR: "10.10.30.0/24", Gateway: "10.10.30.1"},
		}},
		Templates: []model.Template{
			{ID: "pfsense", OS: "freebsd", Role: "router", Version: "1", HW: hw, User: "admin", Password: "pfsense"},
			{ID: "debian-cli", OS: "linux", Role: "endpoint", Version: "1", HW: hw, User: "vagrant", Password: "vagrant"},
			{ID: "win-server-2025", OS: "windows", Role: "endpoint", Version: "1", HW: hw, User: "Administrator", Password: "P@ssw0rd!"},
		},
		Features: []model.Feature{
			{ID: "dhcp-server", AppliesTo: []string{"linux"}, Scripts: map[string]string{"linux": "features/dhcp-server/linux.sh"},
				Params: []model.FeatureParam{{Key: "range_start", Default: "10.10.10.100"}}},
			{ID: "strict-dmz", AppliesTo: []string{"freebsd"}, Scripts: map[string]string{"freebsd": ""}},
		},
	}
}

func fetch(string) ([]byte, error) { return []byte("#!/bin/sh\necho hi\n"), nil }

func TestResolveAutoIPs(t *testing.T) {
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense", Features: []string{"strict-dmz"}},
		{Name: "srv1", Template: "debian-cli", Subnet: "lan_server", Features: []string{"dhcp-server"}},
		{Name: "srv2", Template: "debian-cli", Subnet: "lan_server"},
		{Name: "dc", Template: "win-server-2025", Subnet: "lan_server", IP: "10.10.10.10"},
	}}
	// srv1 prend .10 ? non : dc réserve .10 explicitement -> srv1=.11, srv2=.12
	lab, err := Resolve(testCatalog(), req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range lab.VMs {
		got[v.Name] = v.IP
	}
	if got["dc"] != "10.10.10.10" || got["srv1"] != "10.10.10.11" || got["srv2"] != "10.10.10.12" {
		t.Fatalf("adresses inattendues : %v", got)
	}
	fw := lab.VMs[0]
	if len(fw.NICs) != 4 || fw.NICs[0].Kind != "nat" || fw.NICs[3].Net != "lan_dmz" {
		t.Fatalf("NIC pfSense incorrectes : %+v", fw.NICs)
	}
	var x struct{ XMLName xml.Name }
	if err := xml.Unmarshal(fw.ConfigFiles["config.xml"], &x); err != nil {
		t.Fatalf("config.xml invalide : %v", err)
	}
	cx := string(fw.ConfigFiles["config.xml"])
	for _, want := range []string{"system_information:col1", "Autoriser le reste (Internet, pfSense) depuis lan_dmz", "trigger_initial_wizard", "<if>em3</if>", "<ipaddr>10.10.30.1</ipaddr>", "DMZ isolee", "<sha512-hash>$6$", "<hostname>fw</hostname>"} {
		if !strings.Contains(cx, want) {
			t.Errorf("config.xml ne contient pas %q", want)
		}
	}
	env := string(lab.VMs[1].ConfigFiles["lab.env"])
	for _, want := range []string{"LAB_IP='10.10.10.11'", "LAB_GATEWAY='10.10.10.1'", "LAB_F_DHCP_SERVER_RANGE_START='10.10.10.100'", "LAB_FEATURES='dhcp-server'"} {
		if !strings.Contains(env, want) {
			t.Errorf("lab.env ne contient pas %q\n%s", want, env)
		}
	}
	if _, ok := lab.VMs[1].ConfigFiles["feature-dhcp-server.sh"]; !ok {
		t.Error("script de fonctionnalité absent du CD")
	}
}

func TestResolveDHCP(t *testing.T) {
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "srv", Template: "debian-cli", Subnet: "lan_dmz", Features: []string{"dhcp-server"}},
		{Name: "cli", Template: "debian-cli", Subnet: "lan_dmz", DHCP: true},
		{Name: "cli2", Template: "debian-cli", Subnet: "lan_dmz"},
	}}
	lab, err := Resolve(testCatalog(), req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range lab.VMs {
		got[v.Name] = v.IP
	}
	// la VM en DHCP ne consomme pas d'adresse statique
	if got["srv"] != "10.10.30.10" || got["cli"] != "" || got["cli2"] != "10.10.30.11" {
		t.Fatalf("adresses inattendues : %v", got)
	}
	cli := lab.VMs[2]
	env := string(cli.ConfigFiles["lab.env"])
	if !strings.Contains(env, "LAB_NET_MODE='dhcp'") || len(cli.NICs) != 1 || cli.NICs[0].Kind != "internal" || cli.NICs[0].Net != "lan_dmz" {
		t.Fatalf("VM DHCP mal configurée : %+v\n%s", cli.NICs, env)
	}
	// DHCP + IP imposée, ou DHCP + fonctionnalité serveur : refusés
	for _, bad := range []model.VMRequest{
		{Name: "x", Template: "debian-cli", Subnet: "lan_dmz", DHCP: true, IP: "10.10.30.50"},
		{Name: "x", Template: "debian-cli", Subnet: "lan_dmz", DHCP: true, Features: []string{"dhcp-server"}},
	} {
		r := model.LabRequest{Name: "tp2", Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}, bad}}
		if _, err := Resolve(testCatalog(), r, fetch); err == nil {
			t.Errorf("aurait dû être refusé : %+v", bad)
		}
	}
}

func TestPfSenseDNSOverride(t *testing.T) {
	cat := testCatalog()
	cat.Features = append(cat.Features, model.Feature{ID: "dns-server", AppliesTo: []string{"linux"},
		Scripts: map[string]string{"linux": "features/dns-server/linux.sh"},
		Params:  []model.FeatureParam{{Key: "zone", Default: "lab.local"}}})
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "ns", Template: "debian-cli", Subnet: "lan_dmz", Features: []string{"dns-server"}},
		{Name: "autre", Template: "debian-cli", Subnet: "lan_server"},
	}}
	lab, err := Resolve(cat, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	cx := string(lab.VMs[0].ConfigFiles["config.xml"])
	for _, want := range []string{"<domainoverrides>", "<domain>lab.local</domain>", "<ip>10.10.30.10</ip>", "<custom_options>"} {
		if !strings.Contains(cx, want) {
			t.Errorf("config.xml ne contient pas %q", want)
		}
	}
	var x struct{ XMLName xml.Name }
	if err := xml.Unmarshal(lab.VMs[0].ConfigFiles["config.xml"], &x); err != nil {
		t.Fatalf("config.xml invalide : %v", err)
	}
	b64 := cx[strings.Index(cx, "<custom_options>")+len("<custom_options>") : strings.Index(cx, "</custom_options>")]
	raw, _ := base64.StdEncoding.DecodeString(b64)
	if string(raw) != "server:\nprivate-domain: \"lab.local\"\ndomain-insecure: \"lab.local\"\n" {
		t.Errorf("options Unbound inattendues : %q", raw)
	}
	// sans fonctionnalité DNS : aucune redirection
	req.VMs[1].Features = nil
	lab, _ = Resolve(cat, req, fetch)
	if strings.Contains(string(lab.VMs[0].ConfigFiles["config.xml"]), "domainoverrides") {
		t.Error("redirection DNS présente alors qu'aucune VM n'a le serveur DNS")
	}
	// zone invalide (injection) et zone en double : refusées
	req.VMs[1].Features = []string{"dns-server"}
	req.VMs[1].Params = map[string]string{"dns-server.zone": "x\"; evil"}
	if _, err := Resolve(cat, req, fetch); err == nil {
		t.Error("zone invalide acceptée")
	}
	req.VMs[1].Params = nil
	req.VMs[2].Features = []string{"dns-server"}
	if _, err := Resolve(cat, req, fetch); err == nil {
		t.Error("zone en double acceptée")
	}
}

func TestResolveBridged(t *testing.T) {
	req := model.LabRequest{Name: "tp1", Hypervisor: "vmware", VMs: []model.VMRequest{
		{Name: "a", Template: "debian-cli", Bridged: true},
		{Name: "b", Template: "debian-cli"},
	}}
	lab, err := Resolve(testCatalog(), req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if lab.VMs[0].NICs[0].Kind != "bridged" || lab.VMs[1].NICs[0].Kind != "nat" {
		t.Fatalf("cartes : %+v / %+v", lab.VMs[0].NICs, lab.VMs[1].NICs)
	}
	if !strings.Contains(string(lab.VMs[0].ConfigFiles["lab.env"]), "LAB_NET_MODE='dhcp'") {
		t.Error("une VM en pont doit être en DHCP")
	}
	bad := model.LabRequest{Name: "tp2", Hypervisor: "vmware", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"}, {Name: "x", Template: "debian-cli", Subnet: "lan_dmz", Bridged: true}}}
	if _, err := Resolve(testCatalog(), bad, fetch); err == nil {
		t.Error("pont + réseau pfSense : aurait dû être refusé")
	}
}

func TestResolveErrors(t *testing.T) {
	cases := map[string]model.LabRequest{
		"sans pfSense":       {Name: "a", Hypervisor: "vmware", VMs: []model.VMRequest{{Name: "x", Template: "debian-cli", Subnet: "lan_server"}}},
		"ip hors reseau":     {Name: "a", Hypervisor: "vmware", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}, {Name: "x", Template: "debian-cli", Subnet: "lan_server", IP: "10.10.20.5"}}},
		"ip = gateway":       {Name: "a", Hypervisor: "vmware", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}, {Name: "x", Template: "debian-cli", Subnet: "lan_server", IP: "10.10.10.1"}}},
		"nom trop long":      {Name: "a", Hypervisor: "vmware", VMs: []model.VMRequest{{Name: "unnomvraimenttroplong", Template: "debian-cli"}}},
		"deux pfsense":       {Name: "a", Hypervisor: "vmware", VMs: []model.VMRequest{{Name: "f1", Template: "pfsense"}, {Name: "f2", Template: "pfsense"}}},
		"feature sans ip":    {Name: "a", Hypervisor: "vmware", VMs: []model.VMRequest{{Name: "x", Template: "debian-cli", Features: []string{"dhcp-server"}}}},
		"feature mauvais os": {Name: "a", Hypervisor: "vmware", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}, {Name: "w", Template: "win-server-2025", Subnet: "lan_server", Features: []string{"dhcp-server"}}}},
		"hyperviseur":        {Name: "a", Hypervisor: "xen", VMs: []model.VMRequest{{Name: "x", Template: "debian-cli"}}},
	}
	for name, r := range cases {
		if _, err := Resolve(testCatalog(), r, fetch); err == nil {
			t.Errorf("%s : une erreur était attendue", name)
		}
	}
}

func TestShellQuoting(t *testing.T) {
	if got := shq("it's"); got != `'it'\''s'` {
		t.Fatalf("quote: %s", got)
	}
}

func TestAccount(t *testing.T) {
	cat := testCatalog()
	cat.Account = model.Account{User: "student", Password: "student"}
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", AdminPass: "pf", VMs: []model.VMRequest{
		{Name: "a", Template: "debian-cli"},                                      // compte par défaut du catalogue
		{Name: "b", Template: "debian-cli", User: "labo", Password: "P@ss'w0rd"}, // compte choisi
		{Name: "w", Template: "win-server-2025"},                                 // Windows : inchangé
		{Name: "fw", Template: "pfsense"},
	}}
	lab, err := Resolve(cat, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	env := func(i int) string { return string(lab.VMs[i].ConfigFiles["lab.env"]) }
	for i, want := range [][]string{
		{"LAB_USER='vagrant'", "LAB_LOGIN_USER='student'", "LAB_ADMIN_PASSWORD='student'"},
		{"LAB_USER='vagrant'", "LAB_LOGIN_USER='labo'", `LAB_ADMIN_PASSWORD='P@ss'\''w0rd'`},
		{"LAB_USER='Administrator'", "LAB_LOGIN_USER='student'", "LAB_ADMIN_PASSWORD='student'"}, // Windows : compte créé en plus
		{"LAB_LOGIN_USER=''", "LAB_ADMIN_PASSWORD='pf'"},                                         // pfSense : inchangé
	} {
		for _, w := range want {
			if !strings.Contains(env(i), w) {
				t.Errorf("VM %s : %q absent\n%s", lab.VMs[i].Name, w, env(i))
			}
		}
	}
	if lab.VMs[1].Login != "labo" || !strings.Contains(string(lab.VMs[1].ConfigFiles["lab.json"]), `"login_user": "labo"`) {
		t.Error("compte choisi absent de lab.json")
	}
	for _, u := range []string{"root", "Labo", "1abc", "a b"} {
		bad := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "a", Template: "debian-cli", User: u}}}
		if _, err := Resolve(cat, bad, fetch); err == nil {
			t.Errorf("nom d'utilisateur %q accepté à tort", u)
		}
	}
}

func TestFeatureKinds(t *testing.T) {
	cat := testCatalog()
	cat.Templates = append(cat.Templates, model.Template{ID: "win-11", OS: "windows", Role: "endpoint", Kind: "client", Version: "1", HW: cat.Templates[0].HW})
	cat.Features = append(cat.Features,
		model.Feature{ID: "dhcp-win", AppliesTo: []string{"windows"}, Kinds: []string{"server"}, Scripts: map[string]string{"windows": "features/dhcp-server/windows.ps1"}},
		model.Feature{ID: "ad-join", AppliesTo: []string{"windows"}, Scripts: map[string]string{"windows": "features/ad-join/windows.ps1"}})
	mk := func(tpl, f string) model.LabRequest {
		return model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
			{Name: "fw", Template: "pfsense"}, {Name: "x", Template: tpl, Subnet: "lan_client", Features: []string{f}}}}
	}
	if _, err := Resolve(cat, mk("win-11", "dhcp-win"), fetch); err == nil {
		t.Error("serveur DHCP sur un poste client : aurait dû être refusé")
	}
	if _, err := Resolve(cat, mk("win-11", "ad-join"), fetch); err != nil {
		t.Errorf("jonction au domaine sur un poste client : %v", err)
	}
	if _, err := Resolve(cat, mk("win-server-2025", "dhcp-win"), fetch); err != nil {
		t.Errorf("serveur DHCP sur un serveur (genre non précisé) : %v", err)
	}
}

func TestAutoFeatureAndLinuxADJoin(t *testing.T) {
	cat := testCatalog()
	cat.Templates[2].Kind = "server" // win-server-2025 : son mot de passe sert de défaut à la jonction depuis Linux
	cat.Features = append(cat.Features,
		model.Feature{ID: "guest-tools", Auto: true, AnyNetwork: true, AppliesTo: []string{"windows"}, Scripts: map[string]string{"windows": "features/guest-tools/windows.ps1"}},
		model.Feature{ID: "ad-join", AppliesTo: []string{"linux", "windows"}, Scripts: map[string]string{"linux": "features/ad-join/linux.sh", "windows": "features/ad-join/windows.ps1"},
			Params: []model.FeatureParam{{Key: "domain", Default: "lab.local"}, {Key: "password"}}})
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "w", Template: "win-server-2025"},                                                 // NAT : outils invités quand même
		{Name: "fw", Template: "pfsense"},                                                        // routeur : jamais
		{Name: "d", Template: "debian-cli", Subnet: "lan_client", Features: []string{"ad-join"}}, // jonction depuis Linux
	}}
	lab, err := Resolve(cat, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*VM{}
	for _, v := range lab.VMs {
		byName[v.Name] = v
	}
	if _, ok := byName["w"].ConfigFiles["feature-guest-tools.ps1"]; !ok || !strings.Contains(string(byName["w"].ConfigFiles["lab.json"]), `"guest-tools"`) {
		t.Error("outils invités absents de la VM Windows")
	}
	if strings.Contains(string(byName["fw"].ConfigFiles["lab.json"]), "guest-tools") || strings.Contains(string(byName["d"].ConfigFiles["lab.json"]), "guest-tools") {
		t.Error("outils invités ajoutés à tort (pfSense / Linux)")
	}
	if env := string(byName["d"].ConfigFiles["lab.env"]); !strings.Contains(env, "LAB_F_AD_JOIN_PASSWORD='P@ssw0rd!'") {
		t.Errorf("mot de passe du contrôleur attendu par défaut :\n%s", env)
	}
}

func TestADJoinWithDHCP(t *testing.T) {
	cat := testCatalog()
	cat.Features = append(cat.Features,
		model.Feature{ID: "ad-join", AnyNetwork: true, AppliesTo: []string{"windows"}, Scripts: map[string]string{"windows": "features/ad-join/windows.ps1"}})
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "pc", Template: "win-server-2025", Subnet: "lan_client", DHCP: true, Features: []string{"ad-join"}},
		{Name: "pc2", Template: "win-server-2025", Subnet: "lan_client", DHCP: true, Features: []string{"dhcp-server"}},
	}}
	if _, err := Resolve(cat, req, fetch); err == nil {
		t.Fatal("serveur DHCP en DHCP : doit rester refusé")
	}
	req.VMs = req.VMs[:2]
	if _, err := Resolve(cat, req, fetch); err != nil {
		t.Fatalf("jonction au domaine en DHCP : %v", err)
	}
}

func TestPfSenseDHCPRelay(t *testing.T) {
	cat := testCatalog()
	cat.Network.Subnets[0].Relay = "10.10.10.253" // lan_client -> serveur DHCP de lan_server
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}}}
	lab, err := Resolve(cat, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	x := string(lab.VMs[0].ConfigFiles["config.xml"])
	if !strings.Contains(x, "<dhcrelay>") || !strings.Contains(x, "<interface>lan</interface>") || !strings.Contains(x, "<server>10.10.10.253</server>") {
		t.Fatalf("relais DHCP absent :\n%s", x)
	}
	cat.Network.Subnets[0].Relay = "10.10.20.5" // même réseau
	if _, err := Resolve(cat, req, fetch); err == nil {
		t.Error("relais vers le même réseau : aurait dû être refusé")
	}
	cat.Network.Subnets[0].Relay = ""
	lab, _ = Resolve(cat, req, fetch)
	if strings.Contains(string(lab.VMs[0].ConfigFiles["config.xml"]), "dhcrelay") {
		t.Error("pas de relais demandé : pas de bloc dhcrelay")
	}
}

func TestPfSenseDNSServers(t *testing.T) {
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}}}
	// sans serveur publié : comportement d'origine (DNS du WAN, pas de transmission)
	lab, err := Resolve(testCatalog(), req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	cx := string(lab.VMs[0].ConfigFiles["config.xml"])
	if !strings.Contains(cx, "<dnsallowoverride>") || strings.Contains(cx, "<dnsserver>") || strings.Contains(cx, "<forwarding>") {
		t.Errorf("sans pfsense_dns, config.xml ne doit pas changer :\n%s", cx[:600])
	}
	cat := testCatalog()
	cat.Network.PfSenseDNS = []string{"86.54.11.1", " pas-une-ip "}
	lab, err = Resolve(cat, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	cx = string(lab.VMs[0].ConfigFiles["config.xml"])
	for _, want := range []string{"<dnsserver>86.54.11.1</dnsserver>", "<forwarding></forwarding>"} {
		if !strings.Contains(cx, want) {
			t.Errorf("config.xml ne contient pas %q", want)
		}
	}
	if strings.Contains(cx, "<dnsallowoverride>") || strings.Count(cx, "<dnsserver>") != 1 {
		t.Error("DNS du WAN encore utilisés, ou adresse invalide conservée")
	}
	var x struct{ XMLName xml.Name }
	if err := xml.Unmarshal(lab.VMs[0].ConfigFiles["config.xml"], &x); err != nil {
		t.Fatalf("config.xml invalide : %v", err)
	}
}

func TestRelayPatch(t *testing.T) {
	subs := testCatalog().Network.Subnets // lan_client (lan), lan_server (opt1), lan_dmz (opt2)
	subs[0].Relay, subs[2].Relay = "10.10.10.10", "10.10.10.10"
	php, err := RelayPatch(subs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`$ifs = ['lan', 'opt2'];`, `$srv = ['10.10.10.10'];`, "config_set_path('dhcrelay'", "services_dhcrelay_configure()", "write_config("} {
		if !strings.Contains(string(php), want) {
			t.Errorf("patch.php ne contient pas %q", want)
		}
	}
	none, _ := RelayPatch(testCatalog().Network.Subnets)
	if !strings.Contains(string(none), "$ifs = [];") {
		t.Error("sans relais : liste vide attendue (retrait du relais)")
	}
	subs[1].Relay = "10.10.10.10" // même réseau
	if _, err := RelayPatch(subs); err == nil {
		t.Error("serveur sur le même réseau : erreur attendue")
	}
}

func TestDHCPPatch(t *testing.T) {
	subs := testCatalog().Network.Subnets // lan_client (lan) 10.10.20.0/24, lan_server (opt1), lan_dmz (opt2)
	subs[0].DHCPFrom, subs[0].DHCPTo = "10.10.20.100", "10.10.20.199"
	php, err := DHCPPatch(subs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`$want = ['lan' => ['10.10.20.100', '10.10.20.199']];`, `$all = ['lan', 'opt1', 'opt2'];`, "services_dhcpd_configure()"} {
		if !strings.Contains(string(php), want) {
			t.Errorf("patch.php ne contient pas %q", want)
		}
	}
	bad := []struct{ from, to, relay string }{
		{"10.10.20.200", "10.10.20.100", ""}, // à l'envers
		{"10.10.20.1", "10.10.20.50", ""},    // contient pfSense
		{"10.10.10.100", "10.10.10.199", ""}, // hors du réseau
		{"10.10.20.0", "10.10.20.50", ""},    // adresse du réseau
		{"10.10.20.100", "10.10.20.199", "10.10.10.10"},
	}
	for _, b := range bad {
		s := testCatalog().Network.Subnets
		s[0].DHCPFrom, s[0].DHCPTo = b.from, b.to
		s[1].Relay = b.relay
		if _, err := DHCPPatch(s); err == nil {
			t.Errorf("plage %s-%s (relais %q) : erreur attendue", b.from, b.to, b.relay)
		}
	}
}

func TestSubnetsGivenToLabVMs(t *testing.T) {
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "fw", Template: "pfsense"},
		{Name: "dhcp", Template: "debian-cli", Subnet: "lan_server", Features: []string{"dhcp-server"}},
	}}
	lab, err := Resolve(testCatalog(), req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	env := string(lab.VMs[1].ConfigFiles["lab.env"])
	if !strings.Contains(env, "LAB_SUBNETS='lan_client=10.10.20.0/24=10.10.20.1 lan_server=10.10.10.0/24=10.10.10.1 lan_dmz=10.10.30.0/24=10.10.30.1'") {
		t.Errorf("LAB_SUBNETS absent ou incorrect :\n%s", env)
	}
	if !strings.Contains(string(lab.VMs[1].ConfigFiles["lab.json"]), `"cidr": "10.10.20.0/24"`) {
		t.Error("lab.json : plan d'adressage absent (serveur DHCP d'un autre réseau)")
	}
}

func TestPfSenseDHCPAtCreation(t *testing.T) {
	c := testCatalog()
	subs := append([]model.Subnet(nil), c.Network.Subnets...)
	subs[0].DHCPFrom, subs[0].DHCPTo = "10.10.20.100", "10.10.20.199"
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", Subnets: subs, VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}}}
	lab, err := Resolve(c, req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	cx := lab.VMs[0].ConfigFiles["config.xml"]
	if !strings.Contains(string(cx), "<dhcpd>") || !strings.Contains(string(cx), "<from>10.10.20.100</from>") {
		t.Errorf("serveur DHCP absent de config.xml")
	}
	var x struct{ XMLName xml.Name }
	if err := xml.Unmarshal(cx, &x); err != nil {
		t.Fatalf("config.xml invalide : %v", err)
	}
	subs[1].Relay = "10.10.20.5" // relais + serveur DHCP de pfSense : refusé
	req.Subnets = subs
	if _, err := Resolve(c, req, fetch); err == nil {
		t.Error("relais et serveur DHCP ensemble : erreur attendue")
	}
}

// pfSense 2.9 : toutes les règles doivent avoir un <tracker> unique (sinon la mise à jour de config.xml plante).
func TestPfSenseRuleTrackers(t *testing.T) {
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense", Features: []string{"strict-dmz"}}}}
	lab, err := Resolve(testCatalog(), req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Rules []struct {
			Tracker string `xml:"tracker"`
		} `xml:"filter>rule"`
	}
	if err := xml.Unmarshal(lab.VMs[0].ConfigFiles["config.xml"], &cfg); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range cfg.Rules {
		if r.Tracker == "" || seen[r.Tracker] {
			t.Errorf("tracker absent ou en double : %q", r.Tracker)
		}
		seen[r.Tracker] = true
	}
	if len(cfg.Rules) < 4 {
		t.Errorf("%d règles seulement", len(cfg.Rules))
	}
}

func TestPfSenseAzertyConsole(t *testing.T) {
	lab, err := Resolve(testCatalog(), model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}}}, fetch)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Shell   []string  `xml:"system>shellcmd"`
		Disable *struct{} `xml:"system>firmware>disablecheck"`
	}
	if err := xml.Unmarshal(lab.VMs[0].ConfigFiles["config.xml"], &cfg); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range cfg.Shell {
		found = found || c == "/usr/sbin/kbdcontrol -l fr < /dev/ttyv0 > /dev/null 2>&1"
	}
	if !found || cfg.Disable == nil {
		t.Errorf("shellcmd / disablecheck : %+v", cfg)
	}
}

// Mot de passe admin de pfSense chiffré par le lanceur (vérifiable par crypt() de pfSense, sans dépendre de l'agent).
func TestPfSenseAdminHash(t *testing.T) {
	req := model.LabRequest{Name: "tp1", Hypervisor: "virtualbox", AdminPass: "azerty", VMs: []model.VMRequest{{Name: "fw", Template: "pfsense"}}}
	lab, err := Resolve(testCatalog(), req, fetch)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Users []struct {
			Name string `xml:"name"`
			Hash string `xml:"sha512-hash"`
		} `xml:"system>user"`
	}
	if err := xml.Unmarshal(lab.VMs[0].ConfigFiles["config.xml"], &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Users) == 0 || cfg.Users[0].Name != "admin" || !strings.HasPrefix(cfg.Users[0].Hash, "$6$") {
		t.Fatalf("compte admin : %+v", cfg.Users)
	}
	salt := strings.Split(cfg.Users[0].Hash, "$")[2]
	if sha512Crypt("azerty", salt) != cfg.Users[0].Hash {
		t.Error("le hash ne correspond pas au mot de passe")
	}
	if strings.Contains(string(lab.VMs[0].ConfigFiles["config.xml"]), "@@ADMIN_BCRYPT@@") {
		t.Error("ancien emplacement du hash encore présent")
	}
}
