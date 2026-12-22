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

// TestModelPools : un modèle rangé dans un autre pool n'est pris qu'une fois ce pool ajouté aux pools de modèles ;
// la VM créée depuis lui va dans le pool principal ; le réglage est gardé dans le fichier du serveur.
func TestModelPools(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.Lag, fake.AgentIP, fake.AgentDone = 0, 0, 0
	fake.AddGuest(fauxpve.VM{VMID: 9500, Name: "vmf-debian13", Pool: "modeles-perso", Template: 1, Status: "stopped"})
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
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, NoLogin: true,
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
	type board struct {
		Models []vmRow `json:"modeles"`
		Pools  struct {
			Chosen  []string `json:"choisis"`
			Visible []string `json:"visibles"`
		} `json:"pools_modeles"`
	}
	read := func() board {
		var b board
		w := call("GET", "/api/tableau?srv=demo", "")
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || w.Code != 200 {
			t.Fatalf("tableau : %d %s", w.Code, w.Body.String())
		}
		return b
	}
	has := func(b board, id int) *vmRow {
		for i := range b.Models {
			if b.Models[i].VMID == id {
				return &b.Models[i]
			}
		}
		return nil
	}

	b := read()
	if has(b, 9500) != nil || strings.Join(b.Pools.Visible, ",") != "modeles-perso" || len(b.Pools.Chosen) != 0 {
		t.Fatalf("avant ajout : modèles %+v, pools %+v", b.Models, b.Pools)
	}
	if _, err := s.Servers[0].Client.Template(9500); err == nil {
		t.Fatal("modèle d'un autre pool accepté sans réglage")
	}
	if w := call("POST", "/api/serveurs/pools-modeles", `{"srv":"demo","pools":["pas bon!"]}`); w.Code != 400 {
		t.Fatalf("nom de pool invalide accepté : %d", w.Code)
	}
	if w := call("POST", "/api/serveurs/pools-modeles", `{"srv":"demo","pools":["modeles-perso","vmfactory"]}`); w.Code != 200 {
		t.Fatalf("ajout : %d %s", w.Code, w.Body.String())
	}
	b = read()
	if m := has(b, 9500); m == nil || m.Pool != "modeles-perso" || m.Family != "debian" {
		t.Fatalf("après ajout : %+v", b.Models)
	}
	if m := has(b, 9001); m == nil || m.Pool != "" {
		t.Fatalf("modèle du pool principal : %+v", b.Models)
	}
	if strings.Join(b.Pools.Chosen, ",") != "modeles-perso" { // le pool principal n'est pas gardé en double
		t.Fatalf("pools choisis : %v", b.Pools.Chosen)
	}
	if back, err := pve.LoadConfig(file); err != nil || strings.Join(back.ModelPools, ",") != "modeles-perso" {
		t.Fatalf("réglage non gardé : %v %v", back.ModelPools, err)
	}

	// Sans droit de cloner dans l'autre pool, Proxmox refuse (message clair, rien n'est créé)
	p := s.Servers[0]
	jobs := NewJobs()
	jobs.Poll = 5 * time.Millisecond
	create := func() Job {
		job, err := jobs.Create(p, "admin", CreateRequest{Server: "demo", Template: 9500, Name: "autre-pool", CPUs: 1, MemGB: 1,
			User: "alex", Domain: "maison.internal", Password: "exemple"})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 1000; i++ {
			for _, x := range jobs.Snapshot("demo") {
				if x.ID == job.ID && x.State != "en_cours" {
					return x
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("création : pas terminée")
		return Job{}
	}
	if res := create(); res.State != "echec" || !strings.Contains(res.Message, "VM.Clone") {
		t.Fatalf("clone sans droit : %+v", res)
	}
	// Avec le droit de cloner sur ce pool : la VM va dans le pool principal
	fake.Grant("/pool/modeles-perso", "PersoVM")
	res := create()
	if res.State != "ok" {
		t.Fatalf("création : %+v", res)
	}
	if v, ok := fake.Get(res.VMID); !ok || v.Pool != "vmfactory" {
		t.Fatalf("VM créée hors du pool principal : %+v", v)
	}
}
