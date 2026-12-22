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

// TestSnapshots : créer, lister, revenir, supprimer un instantané depuis la page ; garde-fous (nom, plage, droits).
func TestSnapshots(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!demo", "00000000-0000-0000-0000-000000000000")
	fake.Lag = 0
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
	if err := pve.WriteConfig(filepath.Join(dir, "serveurs", "demo.toml"), cfg); err != nil {
		t.Fatal(err)
	}
	acc, _ := OpenAccounts(dir)
	jobs := NewJobs()
	jobs.Poll = 20 * time.Millisecond
	c := pve.New(cfg)
	c.Wait = 20 * time.Millisecond
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: jobs, Version: "test", DataDir: dir, NoLogin: true,
		Servers: []Proxmox{{ID: "demo", Client: c}}}
	h := s.Handler()
	req := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	run := func(action, name string) Job {
		w := req("/api/vm/instantane", `{"srv":"demo","vmid":8001,"action":"`+action+`","nom":"`+name+`"}`)
		if w.Code != 200 {
			t.Fatalf("%s : %d %s", action, w.Code, w.Body.String())
		}
		var j Job
		_ = json.Unmarshal(w.Body.Bytes(), &j)
		for i := 0; i < 500; i++ {
			for _, x := range s.Jobs.Snapshot("demo") {
				if x.ID == j.ID && x.State != "en_cours" {
					return x
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s : pas terminé", action)
		return Job{}
	}
	names := func() []string {
		w := req("/api/vm/instantanes", `{"srv":"demo","vmid":8001}`)
		var r struct {
			List []pve.Snap `json:"instantanes"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != 200 {
			t.Fatalf("liste : %d %s", w.Code, w.Body.String())
		}
		out := []string{}
		for _, x := range r.List {
			out = append(out, x.Name)
		}
		return out
	}

	if n := names(); len(n) != 0 {
		t.Fatalf("instantanés au départ : %v (« current » ne doit pas apparaître)", n)
	}
	for _, n := range []string{"avant-tp", "apres-tp"} {
		if j := run("creer", n); j.State != "ok" {
			t.Fatalf("création %s : %+v", n, j)
		}
	}
	if n := names(); strings.Join(n, ",") != "avant-tp,apres-tp" {
		t.Fatalf("liste : %v", n)
	}
	if j := run("revenir", "avant-tp"); j.State != "ok" || !strings.Contains(j.Message, "avant-tp") {
		t.Fatalf("retour : %+v", j)
	}
	if j := run("supprimer", "apres-tp"); j.State != "ok" {
		t.Fatalf("suppression : %+v", j)
	}
	if n := names(); strings.Join(n, ",") != "avant-tp" {
		t.Fatalf("après suppression : %v", n)
	}
	// Garde-fous : nom refusé, VM hors de la plage (100 : hors pool), action inconnue
	for _, body := range []string{
		`{"srv":"demo","vmid":8001,"action":"creer","nom":"avec espace"}`,
		`{"srv":"demo","vmid":100,"action":"creer","nom":"essai"}`,
		`{"srv":"demo","vmid":8001,"action":"autre","nom":"essai"}`,
	} {
		if w := req("/api/vm/instantane", body); w.Code != 400 {
			t.Fatalf("%s accepté : %d", body, w.Code)
		}
	}
	if w := req("/api/vm/instantanes", `{"srv":"demo","vmid":100}`); w.Code == 200 {
		t.Fatal("liste d'une VM hors pool acceptée")
	}
	// Droits : le niveau « vmfactory » donne VM.Snapshot ; le niveau « audit » ne permet rien
	if r := s.rights(s.Servers[0], true); !r.Snapshot || !r.Rollback {
		t.Fatalf("niveau vmfactory sans instantanés : %+v", r)
	}
	fake.SetLevel("audit")
	s.forgetRights("demo")
	if r := s.rights(s.Servers[0], true); r.Snapshot || r.Rollback {
		t.Fatalf("niveau audit avec instantanés : %+v", r)
	}
}
