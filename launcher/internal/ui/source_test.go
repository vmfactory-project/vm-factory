package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vmfactory/launcher/internal/deploy"
	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/model"
)

// Étape 2g : choisir la source des images depuis l'interface, sans redémarrer le lanceur.
func TestSourceSettings(t *testing.T) {
	data := t.TempDir()
	www := t.TempDir()
	_ = os.WriteFile(filepath.Join(www, "catalog.json"), []byte(`{"schema":1,"templates":[{"id":"debian-cli","name":"Debian"}]}`), 0o644)
	sw := &fetch.Switch{}
	env := &deploy.Env{DataDir: data, Net: sw, Catalog: model.Catalog{}}
	s := New(env, func() map[string]string { return map[string]string{} })
	s.Source = sw
	h := s.Handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:1"+path, strings.NewReader(body))
		r.Header.Set("X-Token", s.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call("POST", "/api/source/tester", `{"mode":"dossier","dossier":"`+www+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"modeles":1`) {
		t.Fatalf("tester : %d %s", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/source/tester", `{"mode":"dossier","dossier":"`+t.TempDir()+`"}`); w.Code != 400 {
		t.Fatalf("dossier vide accepté au test : %d", w.Code)
	}
	if w := call("POST", "/api/source", `{"mode":"dossier","dossier":"`+filepath.Join(www, "absent")+`"}`); w.Code != 400 {
		t.Fatalf("dossier absent enregistré : %d", w.Code)
	}
	if _, ok := fetch.LoadSettings(data); ok {
		t.Fatal("réglage enregistré malgré l'échec")
	}
	if w := call("POST", "/api/source", `{"mode":"dossier","dossier":"`+www+`"}`); w.Code != 200 {
		t.Fatalf("enregistrement : %d %s", w.Code, w.Body.String())
	}
	if st, ok := fetch.LoadSettings(data); !ok || st.Mode != "dossier" {
		t.Fatalf("réglages : %+v", st)
	}
	// le catalogue vient maintenant du dossier, et l'en-tête le dit
	w := call("GET", "/api/state", "")
	if !strings.Contains(w.Body.String(), `"debian-cli"`) || !strings.Contains(w.Body.String(), `"server":"Dossier `) {
		t.Fatalf("état après changement de source : %s", w.Body.String())
	}
	// adresse de VM Factory sur Proxmox : enregistrée, sans toucher à la source ; refusée si invalide
	if w := call("POST", "/api/source/proxmox", `{"url":"https://192.0.2.50/"}`); w.Code != 200 {
		t.Fatalf("proxmox : %d %s", w.Code, w.Body.String())
	}
	if st, _ := fetch.LoadSettings(data); st.Proxmox != "https://192.0.2.50" || st.Mode != "dossier" {
		t.Fatalf("réglages après proxmox : %+v", st)
	}
	if w := call("POST", "/api/source/proxmox", `{"url":"javascript:alert(1)"}`); w.Code != 400 {
		t.Fatalf("adresse dangereuse acceptée : %d", w.Code)
	}
	if w := call("GET", "/api/state", ""); !strings.Contains(w.Body.String(), `"proxmox":"https://192.0.2.50"`) {
		t.Fatalf("proxmox absent de l'état : %s", w.Body.String())
	}
	// une source d'images ne change pas pendant une opération
	s.mu.Lock()
	s.jobs["x"] = &Job{}
	s.mu.Unlock()
	if w := call("POST", "/api/source", `{"mode":"dossier","dossier":"`+www+`"}`); w.Code != http.StatusConflict {
		t.Fatalf("changement pendant une opération : %d", w.Code)
	}
}
