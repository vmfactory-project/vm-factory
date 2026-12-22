package serveur

// Préparation d'un modèle (tutoriel « Ajouter un modèle ») : la page fabrique le CD d'outils (MODELTOOLS : preparer.sh
// et l'agent Linux de VM Factory) et l'envoie sur le stockage ISO du Proxmox. Aucun outil n'est nécessaire sur le
// PC, sous Linux comme sous Windows.

import (
	"embed"
	"net/http"
	"os"
	"path"
	"path/filepath"

	"vmfactory/launcher/internal/isogen"
)

// ModelToolsISO : nom du CD d'outils sur le Proxmox (préfixe vmf- : VM Factory a le droit de le remplacer).
const ModelToolsISO = "vmf-model-tools.iso"

// modelToolFiles : fichiers du CD, chemins relatifs au dossier du projet.
var modelToolFiles = []string{"tools/model/preparer.sh", "agents/linux/lab-init.sh", "agents/linux/lab-init-early.service", "agents/linux/lab-init-late.service"}

// Copies embarquées dans l'exécutable (identiques aux originaux : TestEmbeddedTools). Le lanceur, livré seul, n'a pas le
// dossier du projet à côté de lui.
//
//go:embed outils
var toolsFS embed.FS

// projectFile : fichier du projet (chemin relatif, un de modelToolFiles), lu dans le dossier du projet s'il est connu
// (serveur du conteneur, développement), sinon dans la copie embarquée.
func (s *Server) projectFile(rel string) ([]byte, error) {
	if s.ProjectDir != "" {
		for _, d := range []string{s.ProjectDir, "..", "."} {
			if _, err := os.Stat(filepath.Join(d, modelToolFiles[0])); err == nil {
				return os.ReadFile(filepath.Join(d, rel))
			}
		}
	}
	return toolsFS.ReadFile("outils/" + path.Base(rel))
}

// ModelToolsCD fabrique le CD d'outils en mémoire.
func (s *Server) ModelToolsCD() ([]byte, error) {
	var files []isogen.File
	for _, f := range modelToolFiles {
		data, err := s.projectFile(f)
		if err != nil {
			return nil, err
		}
		files = append(files, isogen.File{Name: path.Base(f), Data: data})
	}
	return isogen.Build("MODELTOOLS", files), nil
}

// sendModelTools : POST /api/modeles/cd — envoie le CD d'outils sur le stockage ISO du serveur choisi.
func (s *Server) sendModelTools(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		Server string `json:"srv"`
	}
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.find(f.Server)
	if !ok {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	if s.refuseReadOnly(w, p) {
		return
	}
	iso, err := s.ModelToolsCD()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := p.Client.UploadISO(ModelToolsISO, iso); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]string{"volume": p.Client.ISOVolume(ModelToolsISO)})
}
