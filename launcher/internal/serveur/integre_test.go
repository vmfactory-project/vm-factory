package serveur

import (
	"encoding/json"
	"strings"
	"testing"
)

// Étape 2g.3 : la page du conteneur se découpe proprement pour le lanceur, et son dictionnaire anglais est valide.
func TestPagePartsAndEnglish(t *testing.T) {
	css, body, js, err := PageParts()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(css, ":root") || !strings.Contains(css, ":host {") || !strings.Contains(css, ":host(.editing) ") || !strings.Contains(css, ":host header.top { display:none; }") {
		t.Fatal("styles non ramenés à la racine isolée")
	}
	for _, id := range []string{`id="app"`, `id="login"`, `id="first"`, `id="srvBtn"`, `id="rightsBtn"`} {
		if !strings.Contains(body, id) {
			t.Fatalf("contenu sans %s", id)
		}
	}
	if strings.Contains(body, "<script") || !strings.HasPrefix(js, "(function () {") || !strings.Contains(js, "window.VMF_INTEGRE") || !strings.Contains(js, "start();") {
		t.Fatal("script mal découpé")
	}
	head, err := PageHeadCSS()
	if err != nil || !strings.Contains(head, ".pxhead .srvlist .foot button.danger") || strings.Contains(head, "@media") {
		t.Fatalf("styles d'en-tête : %v\n%s", err, head)
	}
	b, err := PageEnglish()
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Dict     map[string]string `json:"dict"`
		Patterns [][]string        `json:"patterns"`
	}
	if err := json.Unmarshal(b, &d); err != nil || len(d.Dict) < 200 || d.Dict["Se connecter"] != "Sign in" {
		t.Fatalf("dictionnaire anglais : %v (%d entrées)", err, len(d.Dict))
	}
	for _, p := range d.Patterns {
		if len(p) != 3 {
			t.Fatalf("motif mal formé : %q", p)
		}
	}
}
