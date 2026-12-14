package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net"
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

func TestStateHasEmptyLabsArrayAndGuards(t *testing.T) {
	env := &deploy.Env{DataDir: t.TempDir(), Catalog: model.Catalog{}}
	s := New(env, func() map[string]string { return map[string]string{"virtualbox": ""} })
	h := s.Handler()

	// sans jeton : refusé
	r := httptest.NewRequest("GET", "http://127.0.0.1:1/api/state", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("attendu 401, obtenu %d", w.Code)
	}
	// mauvais Host : refusé
	r = httptest.NewRequest("GET", "http://evil.example/api/state", nil)
	r.Header.Set("X-Token", s.Token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("attendu 403, obtenu %d", w.Code)
	}
	// avec jeton : "labs" doit être [] et jamais null (le JavaScript lit labs.length)
	r = httptest.NewRequest("GET", "http://127.0.0.1:1/api/state", nil)
	r.Header.Set("X-Token", s.Token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"labs":[]`) {
		t.Fatalf("labs doit valoir [] : %s", w.Body.String())
	}
	var any map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &any); err != nil {
		t.Fatal(err)
	}
}

// Faux serveur : renvoie un catalogue contenant un template publié après le démarrage du lanceur.
type fakeNet struct{ body string }

func (f fakeNet) Bytes(string) ([]byte, error)                                           { return []byte(f.body), nil }
func (f fakeNet) Download(context.Context, string, string, string, fetch.Progress) error { return nil }

func TestStateReloadsCatalog(t *testing.T) {
	env := &deploy.Env{DataDir: t.TempDir(), Catalog: model.Catalog{},
		Net: fakeNet{`{"schema":1,"templates":[{"id":"debian-gui","version":"20261023.1300"}]}`}}
	s := New(env, func() map[string]string { return map[string]string{} })
	r := httptest.NewRequest("GET", "http://127.0.0.1:1/api/state", nil)
	r.Header.Set("X-Token", s.Token)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "20261023.1300") {
		t.Fatalf("le catalogue n'a pas été relu : %s", w.Body.String())
	}
}

// Serveur injoignable : le lanceur reste utilisable (catalogue gardé) et signale le mode hors ligne.
type downNet struct{}

func (downNet) Bytes(string) ([]byte, error) { return nil, errDown }
func (downNet) Download(context.Context, string, string, string, fetch.Progress) error {
	return errDown
}

var errDown = &net.OpError{Op: "dial", Err: errors.New("connexion refusée")}

func TestOfflineAndOpenFolder(t *testing.T) {
	dir := t.TempDir()
	env := &deploy.Env{DataDir: dir, Net: fakeNet{`{"schema":1,"templates":[{"id":"win-11","name":"Windows 11","version":"v2"}]}`}}
	s := New(env, func() map[string]string { return map[string]string{} })
	get := func() map[string]json.RawMessage {
		r := httptest.NewRequest("GET", "http://127.0.0.1:1/api/state", nil)
		r.Header.Set("X-Token", s.Token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		var m map[string]json.RawMessage
		json.Unmarshal(w.Body.Bytes(), &m)
		return m
	}
	if m := get(); string(m["offline"]) != "false" {
		t.Fatalf("en ligne attendu : %s", m["offline"])
	}
	if _, err := os.Stat(deploy.LocalCatalogPath(dir)); err != nil {
		t.Fatal("copie locale du catalogue non écrite")
	}
	// une image copiée depuis le PC d'un camarade apparaît dans la liste
	os.MkdirAll(filepath.Join(dir, "cache", "win-11", "v2"), 0o755)
	os.WriteFile(filepath.Join(dir, "cache", "win-11", "v2", "disk.vmdk"), []byte("x"), 0o644)
	env.Net = downNet{}
	m := get()
	if string(m["offline"]) != "true" || !strings.Contains(string(m["catalog"]), "win-11") {
		t.Fatalf("hors ligne attendu, catalogue gardé : %s / %s", m["offline"], m["catalog"])
	}
	if !strings.Contains(string(m["cache"]), `"id":"win-11","name":"Windows 11","version":"v2"`) || !strings.Contains(string(m["cache"]), `"current":true,"complete":true`) {
		t.Errorf("image absente de la liste : %s", m["cache"])
	}
	// « Ouvrir le dossier »
	var opened string
	s.OpenFolder = func(d string) error { opened = d; return nil }
	r := httptest.NewRequest("POST", "http://127.0.0.1:1/api/cache/open", strings.NewReader("{}"))
	r.Header.Set("X-Token", s.Token)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 || opened != filepath.Join(dir, "cache") {
		t.Errorf("ouverture : %d %q %s", w.Code, opened, w.Body.String())
	}
}
