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

// Étape 2g.2 : l'onglet « Proxmox » affiche la page du conteneur par le relais du lanceur.
func TestProxmoxRelay(t *testing.T) {
	var gotCookie, gotHost string
	px := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie, gotHost = r.Header.Get("Cookie"), r.Host
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		if r.URL.Path == "/api/etat" {
			_ = json.NewEncoder(w).Encode(map[string]bool{"connexion": true})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "vmf_session", Value: "abc", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		http.SetCookie(w, &http.Cookie{Name: "autre", Value: "x", Path: "/"})
		_, _ = io.WriteString(w, "page du conteneur")
	}))
	px.Config.ErrorLog = log.New(io.Discard, "", 0)
	px.StartTLS()
	defer px.Close()

	data := t.TempDir()
	env := &deploy.Env{DataDir: data, Catalog: model.Catalog{}}
	s := New(env, func() map[string]string { return map[string]string{} })
	if err := s.StartRelay("127.0.0.1:41000"); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	call := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:41000"+path, strings.NewReader(body))
		r.Header.Set("X-Token", s.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if s.relayURL() != "" {
		t.Fatal("relais annoncé sans adresse réglée")
	}
	// Test : certificat privé, empreinte à comparer ; refus de l'http et d'une empreinte qui ne correspond pas
	w := call("/api/source/proxmox/tester", `{"url":"`+px.URL+`"}`)
	var p fetch.ProbeResult
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	if w.Code != 200 || p.Trusted || p.Fingerprint == "" {
		t.Fatalf("test : %d %s", w.Code, w.Body.String())
	}
	if w := call("/api/source/proxmox", `{"url":"`+strings.Replace(px.URL, "https", "http", 1)+`"}`); w.Code != 400 {
		t.Fatalf("http accepté : %d", w.Code)
	}
	if w := call("/api/source/proxmox", `{"url":"`+px.URL+`","empreinte":"AA:BB"}`); w.Code != 400 {
		t.Fatalf("mauvaise empreinte acceptée : %d", w.Code)
	}
	if w := call("/api/source/proxmox", `{"url":"`+px.URL+`","empreinte":"`+p.Fingerprint+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"relais":"http://127.0.0.1:`) {
		t.Fatalf("enregistrement : %d %s", w.Code, w.Body.String())
	}
	relayURL := s.relayURL()

	// Par le relais : page reçue, cookie renommé sans Secure, seul ce cookie transmis, cadre du lanceur autorisé
	req, _ := http.NewRequest("GET", relayURL, nil)
	req.AddCookie(&http.Cookie{Name: relayCookie, Value: "abc"})
	req.AddCookie(&http.Cookie{Name: "secret_d_un_autre_site", Value: "ne-doit-pas-partir"})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "page du conteneur" {
		t.Fatalf("page : %d %s", resp.StatusCode, body)
	}
	if gotCookie != "vmf_session=abc" || !strings.HasPrefix(px.URL, "https://"+gotHost) {
		t.Fatalf("envoyé au conteneur : cookie %q, hôte %q", gotCookie, gotHost)
	}
	sc := resp.Header.Values("Set-Cookie")
	if len(sc) != 1 || !strings.HasPrefix(sc[0], relayCookie+"=abc") || strings.Contains(sc[0], "Secure") || !strings.Contains(sc[0], "HttpOnly") {
		t.Fatalf("cookies renvoyés : %q", sc)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors http://127.0.0.1:41000 http://localhost:41000") || strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("CSP : %s", csp)
	}
	if resp.Header.Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS transmis")
	}
	// Autre nom d'hôte (DNS rebinding) : refusé
	req, _ = http.NewRequest("GET", relayURL, nil)
	req.Host = "piege.example"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hôte inattendu : %v %v", resp, err)
	}
	// Certificat changé : le relais refuse et l'explique
	st, _ := fetch.LoadSettings(data)
	st.ProxmoxPin = "00:11:22"
	_ = fetch.SaveSettings(data, st)
	resp, err = http.Get(relayURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "empreinte") {
		t.Fatalf("certificat changé : %d %s", resp.StatusCode, body)
	}
	// Adresse retirée : plus de relais annoncé
	if w := call("/api/source/proxmox", `{"url":""}`); w.Code != 200 || s.relayURL() != "" {
		t.Fatalf("retrait : %d %s", w.Code, w.Body.String())
	}
}
