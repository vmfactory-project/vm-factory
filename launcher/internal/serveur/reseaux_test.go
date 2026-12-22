package serveur

import (
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/fauxpve"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/pve"
)

// TestLabCDInternal : réglages d'une VM sur un réseau interne (adresse fixe et passerelle du pfSense choisi, ou DHCP).
func TestLabCDInternal(t *testing.T) {
	r := CreateRequest{Name: "srv-a", CPUs: 1, MemGB: 1, User: "alex", Password: "exemple", Domain: "maison.internal",
		Network: "lab1", AddrMode: "auto", reserved: map[string][]string{"lab1": {"172.20.5.10"}}}
	net := &model.Subnet{CIDR: "172.20.5.0/24", Gateway: "172.20.5.254"}
	v, _, err := labCD(r, "debian", "user", net)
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
	v, _, err = labCD(r, "debian", "user", net)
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
	sent := false
	for i := 0; i < 500 && res.State == ""; i++ {
		for _, x := range jobs.Snapshot("demo") {
			if x.ID == job.ID {
				if x.VMID != 0 && strings.Contains(x.Step, "agent VM Factory") && !sent {
					// par les boutons de la page, comme l'utilisateur : permis pendant la création
					act := map[bool]string{false: "arreter", true: "supprimer"}[del]
					if _, err := jobs.Action(p, "admin", x.VMID, act); err != nil {
						t.Fatalf("%s refusé pendant la création : %v", act, err)
					}
					sent = true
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

// TestCreateNetNeedsReboot : agent du modèle qui écrit le profil réseau trop tard (carte sans adresse jusqu'au
// redémarrage) → VM Factory redémarre la VM une fois et la création aboutit.
func TestCreateNetNeedsReboot(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.Lag, fake.AgentIP, fake.AgentDone, fake.NetNeedsReboot = 0, 0, 0, true
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	cfg := pve.Config{Name: "Démo", URL: ts.URL, Node: "pve", Pool: "vmfactory", ISOStorage: "local", VMStorage: "local-lvm",
		TokenID: "vmfactory@pve!demo", TokenSecret: "00000000-0000-0000-0000-000000000000",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw), WANBridge: "vmbr0", VMIDMin: 8000, VMIDMax: 8999}
	jobs := NewJobs()
	jobs.Poll, jobs.AgentWait = 10*time.Millisecond, 20*time.Second
	p := Proxmox{ID: "demo", Client: pve.New(cfg)}
	job, err := jobs.Create(p, "admin", CreateRequest{Server: "demo", Template: 9001, Name: "fixe", CPUs: 1, MemGB: 1,
		User: "alex", Domain: "maison.internal", Password: "exemple"})
	if err != nil {
		t.Fatal(err)
	}
	var res Job
	for i := 0; i < 1500 && res.State == ""; i++ {
		for _, x := range jobs.Snapshot("demo") {
			if x.ID == job.ID && x.State != "en_cours" {
				res = x
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if res.State != "ok" || !strings.Contains(res.Message, "prête") {
		t.Fatalf("création non aboutie après redémarrage : %+v", res)
	}
}
