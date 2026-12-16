package serveur

// Préparation d'un modèle (tutoriel « Ajouter un modèle ») : la page fabrique le CD d'outils (MODELTOOLS : preparer.sh
// et l'agent Linux de VM Factory) et l'envoie sur le stockage ISO du Proxmox. Aucun outil n'est nécessaire sur le
// PC, sous Linux comme sous Windows.

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"vmfactory/launcher/internal/isogen"
)

// ModelToolsISO : nom du CD d'outils sur le Proxmox (préfixe vmf- : VM Factory a le droit de le remplacer).
const ModelToolsISO = "vmf-model-tools.iso"

// modelToolFiles : fichiers du CD, chemins relatifs au dossier du projet.
var modelToolFiles = []string{"tools/model/preparer.sh", "agents/linux/lab-init.sh", "agents/linux/lab-init-early.service", "agents/linux/lab-init-late.service"}

// projectDir : dossier du projet (celui qui contient tools/ et agents/), cherché autour du dossier courant.
func (s *Server) projectDir() (string, error) {
	cands := []string{s.ProjectDir, "..", "."}
	for _, d := range cands {
		if d == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(d, modelToolFiles[0])); err == nil {
			return d, nil
		}
	}
	return "", fmt.Errorf("dossier du projet introuvable (tools/model/preparer.sh) : lancez le serveur depuis le dossier launcher, ou indiquez -projet")
}

// ModelToolsCD fabrique le CD d'outils en mémoire.
func (s *Server) ModelToolsCD() ([]byte, error) {
	dir, err := s.projectDir()
	if err != nil {
		return nil, err
	}
	var files []isogen.File
	for _, f := range modelToolFiles {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return nil, err
		}
		files = append(files, isogen.File{Name: filepath.Base(f), Data: data})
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
