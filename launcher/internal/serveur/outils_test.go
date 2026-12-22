package serveur

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestEmbeddedTools : les copies embarquées (outils/) sont identiques aux originaux du projet. En cas d'échec :
// recopier le fichier modifié dans launcher/internal/serveur/outils/.
func TestEmbeddedTools(t *testing.T) {
	s := &Server{} // lanceur : pas de dossier du projet
	for _, f := range modelToolFiles {
		got, err := s.projectFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if want, err := os.ReadFile(filepath.Join("../../..", f)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s : copie embarquée différente de l'original (%v)", f, err)
		}
	}
	if iso, err := s.ModelToolsCD(); err != nil || len(iso) == 0 {
		t.Fatalf("CD d'outils sans dossier du projet : %v", err)
	}
}
