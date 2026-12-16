package serveur

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/fauxpve"
	"vmfactory/launcher/internal/pve"
)

// Étape 2f.8 : deux nœuds d'un même cluster, chacun avec son compte et ses propres droits ; lecture seule.
func TestClusterAccountsAndReadOnly(t *testing.T) {
	fake := fauxpve.New("vmfactory@pve!serveur", "22222222-2222-2222-2222-222222222222")
	fake.Cluster, fake.ExtraNodes = "labo", []string{"pve2"}
	fake.SetLevel("toutes") // ancien compte commun, avec des droits larges : il ne doit pas déteindre sur les nouveaux
	ts := httptest.NewUnstartedServer(fake)
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	defer ts.Close()
	dir := t.TempDir()
	_ = EnsureDataDir(dir)
	acc, _ := OpenAccounts(dir)
	s := &Server{Accounts: acc, Sessions: NewSessions(time.Hour, 24*time.Hour), Jobs: NewJobs(), Version: "test", DataDir: dir, NoLogin: true}
	h := s.Handler()
	req := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		if body == "" {
			r = httptest.NewRequest("GET", path, nil)
		}
		r.Host = "127.0.0.1:8443"
		r.Header.Set("X-VMF", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	fp, err := pve.ProbeFingerprint(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	add := func(url, name, node, level string) *httptest.ResponseRecorder {
		w := req("/api/serveurs/connexion", `{"url":"`+url+`","empreinte":"`+fp+`","motdepasse":"`+fauxpve.RootPassword+`"}`)
		var c struct {
			Session string `json:"session"`
			Cluster string `json:"cluster"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &c)
		if w.Code != 200 || c.Cluster != "labo" {
			t.Fatalf("connexion : %d %s", w.Code, w.Body.String())
		}
		return req("/api/serveurs/preparer", `{"session":"`+c.Session+`","niveau":"`+level+`","nom":"`+name+`","noeud":"`+node+
			`","pool":"vmfactory","stockage_vm":"local-lvm","stockage_iso":"local","pont":"vmbr0","vmid_min":8000,"vmid_max":8999}`)
	}
	rights := func(id string) pve.Rights {
		var r pve.Rights
		_ = json.Unmarshal(req("/api/droits?srv="+id+"&relire=1", "").Body.Bytes(), &r)
		return r
	}
	conf := func(id string) pve.Config {
		c, err := pve.LoadConfig(filepath.Join(dir, "serveurs", id+".toml"))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// 1. Deux nœuds du cluster : chacun son compte, son jeton et son niveau
	if w := add(ts.URL, "Front", "pve", "audit"); w.Code != 200 {
		t.Fatalf("ajout Front : %d %s", w.Code, w.Body.String())
	}
	if w := add(ts.URL, "Labo", "pve2", "vmfactory"); w.Code != 200 {
		t.Fatalf("ajout Labo : %d %s", w.Code, w.Body.String())
	}
	front, labo := conf("front"), conf("labo")
	if front.TokenID != "vmfactory-pve@pve!serveur" || labo.TokenID != "vmfactory-pve2@pve!serveur" || front.TokenSecret == labo.TokenSecret {
		t.Fatalf("comptes : %s / %s", front.TokenID, labo.TokenID)
	}
	// L'ajout du deuxième nœud n'a pas coupé le premier, et chacun garde son niveau
	if _, err := pve.New(front).Version(); err != nil {
		t.Fatalf("jeton du premier nœud coupé : %v", err)
	}
	if r := rights("front"); r.Level != "audit" || r.VMs {
		t.Fatalf("droits Front : %+v", r)
	}
	if r := rights("labo"); r.Level != "vmfactory" || !r.VMs || r.AllVMs {
		t.Fatalf("droits Labo : %+v", r)
	}
	// 2. Changer les droits d'un nœud ne change pas ceux de l'autre
	if w := req("/api/serveurs/droits", `{"srv":"labo","niveau":"toutes","motdepasse":"`+fauxpve.RootPassword+`"}`); w.Code != 200 {
		t.Fatalf("droits Labo : %d %s", w.Code, w.Body.String())
	}
	if r := rights("front"); r.Level != "audit" || r.VMs {
		t.Fatalf("Front modifié par le changement de Labo : %+v", r)
	}
	if r := rights("labo"); r.Level != "toutes" {
		t.Fatalf("Labo : %+v", r)
	}
	// 3. Le même nœud sous une autre adresse : le jeton est réutilisé, pas recréé (sinon Labo serait coupé)
	alt := strings.Replace(ts.URL, "127.0.0.1", "localhost", 1)
	if w := add(alt, "Labo-distant", "pve2", "toutes"); w.Code != 200 {
		t.Fatalf("ajout Labo-distant : %d %s", w.Code, w.Body.String())
	}
	if conf("labo-distant").TokenSecret != labo.TokenSecret {
		t.Fatal("jeton recréé pour le même nœud")
	}
	if _, err := pve.New(labo).Version(); err != nil {
		t.Fatalf("Labo coupé par l'ajout de Labo-distant : %v", err)
	}
	// 4. Chaque serveur ne voit que les VM de son nœud ; il refuse d'agir sur celles d'un autre nœud
	var d struct {
		VMs []vmRow `json:"vms"`
	}
	_ = json.Unmarshal(req("/api/tableau?srv=labo", "").Body.Bytes(), &d)
	if len(d.VMs) != 0 {
		t.Fatalf("Labo (pve2) affiche des VM de pve : %+v", d.VMs)
	}
	_ = json.Unmarshal(req("/api/tableau?srv=front", "").Body.Bytes(), &d)
	if len(d.VMs) == 0 {
		t.Fatal("Front (pve) n'affiche pas ses VM")
	}
	p, _ := s.find("labo")
	if err := p.Client.Start(8001); err == nil || !strings.Contains(err.Error(), "nœud") {
		t.Fatalf("action sur une VM d'un autre nœud : %v", err)
	}
	// 5. Ancienne installation (compte commun au cluster) : changer ses droits est refusé, avec l'explication
	old := front
	old.Name, old.Node, old.TokenID, old.TokenSecret = "Ancien", "pve", "vmfactory@pve!serveur", "22222222-2222-2222-2222-222222222222"
	if _, err := s.saveServer(old); err != nil {
		t.Fatal(err)
	}
	if w := req("/api/serveurs/droits", `{"srv":"ancien","niveau":"audit","motdepasse":"`+fauxpve.RootPassword+`"}`); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), "vmfactory-pve@pve") {
		t.Fatalf("compte commun : %d %s", w.Code, w.Body.String())
	}

	// 6. Lecture seule : tout ce qui écrit est grisé et refusé, la lecture continue
	if w := req("/api/serveurs/lecture-seule", `{"srv":"labo","actif":true}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"lecture_seule":true`) {
		t.Fatalf("lecture seule : %d %s", w.Code, w.Body.String())
	}
	if r := rights("labo"); !r.ReadOnly || r.VMs || r.Update || r.BackupAll || r.Level != "toutes" {
		t.Fatalf("droits en lecture seule : %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "serveurs", "labo.toml")); !strings.Contains(string(b), "lecture_seule = true") {
		t.Fatal("lecture seule non enregistrée")
	}
	if !conf("labo").ReadOnly {
		t.Fatal("lecture seule non relue")
	}
	for path, body := range map[string]string{
		"/api/vm/creer":          `{"srv":"labo","modele":9001,"nom":"x"}`,
		"/api/vm/action":         `{"srv":"labo","vmid":8000,"action":"demarrer"}`,
		"/api/maj/action":        `{"srv":"labo","vmid":8000,"action":"verifier"}`,
		"/api/modeles/cd":        `{"srv":"labo"}`,
		"/api/audit/sauvegarder": `{"srv":"labo","vmid":100,"stockage":"local"}`,
	} {
		if w := req(path, body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "lecture seule") {
			t.Fatalf("%s en lecture seule : %d %s", path, w.Code, w.Body.String())
		}
	}
	p, _ = s.find("labo")
	if err := p.Client.UploadISO("x.iso", []byte("x")); !errors.Is(err, pve.ErrReadOnly) {
		t.Fatalf("écriture du client en lecture seule : %v", err)
	}
	if w := req("/api/tableau?srv=labo", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"lecture_seule":true`) {
		t.Fatalf("tableau en lecture seule : %d", w.Code)
	}
	if w := req("/api/serveurs/lecture-seule", `{"srv":"labo","actif":false}`); w.Code != 200 {
		t.Fatalf("fin de lecture seule : %d", w.Code)
	}
	if r := rights("labo"); r.ReadOnly || !r.VMs {
		t.Fatalf("droits après la lecture seule : %+v", r)
	}
}

func TestAccountFor(t *testing.T) {
	for _, c := range []struct {
		node    string
		cluster bool
		want    string
	}{{"pve", false, "vmfactory@pve"}, {"pve2", true, "vmfactory-pve2@pve"}, {"PVE-Front", true, "vmfactory-pve-front@pve"}, {"", true, "vmfactory@pve"}} {
		if got := pve.AccountFor(c.node, c.cluster); got != c.want || !pve.IsServiceUser(got) {
			t.Errorf("AccountFor(%q, %v) = %q, attendu %q", c.node, c.cluster, got, c.want)
		}
	}
	for _, u := range []string{"root@pam", "vmfactory-@pve", "vmfactory-x@pam", "autre@pve"} {
		if pve.IsServiceUser(u) {
			t.Errorf("%q pris pour un compte de VM Factory", u)
		}
	}
}
