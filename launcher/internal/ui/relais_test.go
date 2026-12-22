package ui

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vmfactory/launcher/internal/deploy"
	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/model"
)

// Étape 2g.3 : l'onglet « Proxmox » dessine la page du conteneur dans le lanceur ; seules les données passent par le relais.
func TestProxmoxRelay(t *testing.T) {
	var gotCookie, gotHost, gotPath, gotToken string
	px := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie, gotHost, gotPath, gotToken = r.Header.Get("Cookie"), r.Host, r.URL.Path, r.Header.Get("X-Token")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		if r.URL.Path == "/api/etat" {
			_ = json.NewEncoder(w).Encode(map[string]bool{"connexion": true})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "vmf_session", Value: "abc", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		http.SetCookie(w, &http.Cookie{Name: "autre", Value: "x", Path: "/"})
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	px.Config.ErrorLog = log.New(io.Discard, "", 0)
	px.StartTLS()
	defer px.Close()

	data := t.TempDir()
	env := &deploy.Env{DataDir: data, Catalog: model.Catalog{}}
	s := New(env, func() map[string]string { return map[string]string{} })
	h := s.Handler()
	call := func(method, path, body string, token bool, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:41000"+path, strings.NewReader(body))
		if token {
			r.Header.Set("X-Token", s.Token)
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// Les trois parties de la page et le dictionnaire anglais viennent du lanceur lui-même
	for path, want := range map[string]string{"/px/page.css": ":host", "/px/page.html": `id="app"`, "/px/page.js": "VMF_INTEGRE", "/px/en.json": `"dict"`} {
		if w := call("GET", path, "", false); w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s : %d", path, w.Code)
		}
	}
	// Sans aucun réglage : « Depuis ce PC », le serveur intégré répond, sans connexion ni serveur Proxmox déclaré
	pc := func(token bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://127.0.0.1:41000/px/api/etat", nil)
		r.Header.Set("X-VMF", "1")
		if token {
			r.Header.Set("X-Token", s.Token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := pc(true); w.Code != 200 || !strings.Contains(w.Body.String(), `"version"`) {
		t.Fatalf("depuis ce PC : %d %s", w.Code, w.Body.String())
	}
	if w := pc(false); w.Code != http.StatusUnauthorized {
		t.Fatalf("depuis ce PC, sans jeton : %d", w.Code)
	}
	if w := call("POST", "/api/source/proxmox/via", `{"via":"autre"}`, true); w.Code != 400 {
		t.Fatalf("connexion inconnue acceptée : %d", w.Code)
	}
	if w := call("POST", "/api/source/proxmox/via", `{"via":"conteneur"}`, true); w.Code != 200 {
		t.Fatalf("via un conteneur : %d %s", w.Code, w.Body.String())
	}
	// Via un conteneur sans adresse réglée : rien à relayer
	if w := call("GET", "/px/api/etat", "", true); w.Code != http.StatusNotFound {
		t.Fatalf("relais sans adresse : %d", w.Code)
	}
	// Réglage : test (certificat privé, empreinte à comparer), refus de l'http et d'une empreinte fausse
	w := call("POST", "/api/source/proxmox/tester", `{"url":"`+px.URL+`"}`, true)
	var p fetch.ProbeResult
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	if w.Code != 200 || p.Trusted || p.Fingerprint == "" {
		t.Fatalf("test : %d %s", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/source/proxmox", `{"url":"`+strings.Replace(px.URL, "https", "http", 1)+`"}`, true); w.Code != 400 {
		t.Fatalf("http accepté : %d", w.Code)
	}
	if w := call("POST", "/api/source/proxmox", `{"url":"`+px.URL+`","empreinte":"AA:BB"}`, true); w.Code != 400 {
		t.Fatalf("mauvaise empreinte acceptée : %d", w.Code)
	}
	if w := call("POST", "/api/source/proxmox", `{"url":"`+px.URL+`","empreinte":"`+p.Fingerprint+`"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"relais":true`) {
		t.Fatalf("enregistrement : %d %s", w.Code, w.Body.String())
	}
	// Sans le jeton du lanceur (une autre page web ouverte sur ce PC) : refusé
	if w := call("GET", "/px/api/vms", "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("relais sans jeton : %d", w.Code)
	}
	// Relais : /px/api/… → /api/…, seul le cookie de session part (sous son vrai nom), le jeton du lanceur reste ici
	w = call("GET", "/px/api/vms", "", true, &http.Cookie{Name: relayCookie, Value: "abc"}, &http.Cookie{Name: "secret_d_un_autre_site", Value: "x"})
	if w.Code != 200 || w.Body.String() != `{"ok":true}` {
		t.Fatalf("relais : %d %s", w.Code, w.Body.String())
	}
	if gotPath != "/api/vms" || gotCookie != "vmf_session=abc" || gotToken != "" || !strings.HasPrefix(px.URL, "https://"+gotHost) {
		t.Fatalf("envoyé au conteneur : chemin %q, cookie %q, jeton %q, hôte %q", gotPath, gotCookie, gotToken, gotHost)
	}
	sc := w.Header().Values("Set-Cookie")
	if len(sc) != 1 || !strings.HasPrefix(sc[0], relayCookie+"=abc") || !strings.Contains(sc[0], "Path=/px/") || strings.Contains(sc[0], "Secure") || !strings.Contains(sc[0], "HttpOnly") {
		t.Fatalf("cookies renvoyés : %q", sc)
	}
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS transmis")
	}
	// Certificat changé : refusé, avec l'explication, au format de l'API du conteneur
	st, _ := fetch.LoadSettings(data)
	st.ProxmoxPin = "00:11:22"
	_ = fetch.SaveSettings(data, st)
	w = call("GET", "/px/api/vms", "", true)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "empreinte") || !strings.Contains(w.Body.String(), `"erreur"`) {
		t.Fatalf("certificat changé : %d %s", w.Code, w.Body.String())
	}
	// Adresse retirée : plus de relais
	if w := call("POST", "/api/source/proxmox", `{"url":""}`, true); w.Code != 200 || s.relayConfigured() {
		t.Fatalf("retrait : %d %s", w.Code, w.Body.String())
	}
}
