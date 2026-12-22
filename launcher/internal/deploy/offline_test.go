package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/model"
)

type downNet struct{}

func (downNet) Bytes(string) ([]byte, error) { return nil, errors.New("serveur injoignable") }
func (downNet) Download(context.Context, string, string, string, fetch.Progress) error {
	return errors.New("serveur injoignable")
}

func TestOfflineScriptsAndCatalog(t *testing.T) {
	dir := t.TempDir()
	c := model.Catalog{Templates: []model.Template{{ID: "debian-cli", Version: "1"}},
		Features: []model.Feature{{ID: "web-server", Scripts: map[string]string{"linux": "features/web-server/linux.sh"}}}}
	e := &Env{DataDir: dir, Net: &fakeNet{}, Catalog: c}
	e.prefetchScripts(c)
	e.SaveLocalCatalog([]byte(`{"schema":1}`))
	off := filepath.Join(dir, "cache", offlineName)
	for _, f := range []string{"catalog.json", filepath.Join("features", "web-server", "linux.sh")} {
		if _, err := os.Stat(filepath.Join(off, f)); err != nil {
			t.Fatalf("%s absent du dossier hors ligne : %v", f, err)
		}
	}
	// serveur coupé : la copie est utilisée
	e.Net = downNet{}
	if b, err := e.fetchFile("features/web-server/linux.sh"); err != nil || string(b) != "#!/bin/sh\n" {
		t.Fatalf("script hors ligne : %q %v", b, err)
	}
	if _, err := e.fetchFile("features/absent/linux.sh"); err == nil {
		t.Error("un script jamais récupéré doit donner une erreur")
	}
	if _, err := e.fetchFile("../../etc/passwd"); err == nil {
		t.Error("chemin hors du dossier accepté")
	}
	// le dossier hors ligne n'est pas une image, et « Vider » le garde
	for _, im := range e.Cache().Images {
		if isOfflineDir(im.ID) {
			t.Errorf("dossier hors ligne affiché comme une image : %+v", im)
		}
	}
	if e.DeleteImage(offlineName, "features") == nil {
		t.Error("le dossier hors ligne ne doit pas pouvoir être supprimé comme une image")
	}
	_ = os.MkdirAll(filepath.Join(dir, "cache", "debian-cli", "1"), 0o755)
	if err := e.ClearCache(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(off, "catalog.json")); err != nil {
		t.Error("« Vider » a supprimé le catalogue hors ligne")
	}
	if _, err := os.Stat(filepath.Join(dir, "cache", "debian-cli")); err == nil {
		t.Error("« Vider » n'a pas supprimé les images")
	}
	// un PC neuf trouve le catalogue copié avec le dossier des images
	if ps := OfflineCatalogPaths(dir); ps[1] != filepath.Join(off, "catalog.json") {
		t.Errorf("chemins : %v", ps)
	}
}
