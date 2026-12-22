package fetch

// Réglages du lanceur enregistrés sur le PC (étape 2g) : source des images et adresse de VM Factory sur Proxmox.
// Fichier <données du lanceur>/source.json (droits 600).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Settings : réglages choisis dans l'interface du lanceur.
type Settings struct {
	Mode    string `json:"mode"`                // "dossier" (sur ce PC) ou "serveur" (serveur existant)
	Folder  string `json:"dossier,omitempty"`   // mode dossier : chemin du dossier d'images
	URL     string `json:"url,omitempty"`       // mode serveur : adresse (http:// ou https://)
	Pin     string `json:"empreinte,omitempty"` // mode serveur en HTTPS à certificat privé : empreinte validée
	Proxmox string `json:"proxmox,omitempty"`   // adresse de VM Factory sur Proxmox (onglet « Proxmox »)
	// ProxmoxPin : empreinte validée du certificat de cette page (certificat privé du conteneur) ; vide si le
	// certificat est reconnu par le système (ex. adresse Tailscale ts.net).
	ProxmoxPin string `json:"empreinte_proxmox,omitempty"`
	// ProxmoxVia : qui parle à Proxmox, ViaPC (ce lanceur) ou ViaContainer (VM Factory installé dans un conteneur)
	ProxmoxVia string `json:"proxmox_via,omitempty"`
}

const (
	ViaPC        = "pc"
	ViaContainer = "conteneur"
)

// Via : connexion à Proxmox choisie ; à défaut, le conteneur s'il est déjà réglé, sinon ce PC.
func (s Settings) Via() string {
	if s.ProxmoxVia == ViaPC || s.ProxmoxVia == ViaContainer {
		return s.ProxmoxVia
	}
	if s.Proxmox != "" {
		return ViaContainer
	}
	return ViaPC
}

// SettingsFile : chemin du fichier des réglages.
func SettingsFile(dataDir string) string { return filepath.Join(dataDir, "source.json") }

// LoadSettings : réglages enregistrés (ok = faux s'il n'y en a pas encore).
func LoadSettings(dataDir string) (Settings, bool) {
	var s Settings
	b, err := os.ReadFile(SettingsFile(dataDir))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return Settings{}, false
	}
	return s, s.Mode == "dossier" || s.Mode == "serveur"
}

// SaveSettings enregistre les réglages (écriture atomique, droits 600).
func SaveSettings(dataDir string, s Settings) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := SettingsFile(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, SettingsFile(dataDir))
}

// CheckURL : adresse http:// ou https:// avec un hôte (pour le serveur d'images et pour Proxmox).
func CheckURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", errors.New("adresse invalide : elle doit commencer par http:// ou https:// (ex. https://192.0.2.50)")
	}
	return raw, nil
}

// Build : la source correspondant aux réglages, et sa description pour l'en-tête de l'interface.
func Build(s Settings) (Source, string, error) {
	switch s.Mode {
	case "dossier":
		if s.Folder == "" {
			return nil, "", errors.New("aucun dossier d'images indiqué")
		}
		abs, err := filepath.Abs(s.Folder)
		if err != nil {
			return nil, "", err
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return nil, "", fmt.Errorf("dossier introuvable : %s", abs)
		}
		return Folder{Root: abs}, "Dossier " + abs, nil
	case "serveur":
		u, err := CheckURL(s.URL)
		if err != nil {
			return nil, "", err
		}
		c, err := NewPinned(u, s.Pin)
		if err != nil {
			return nil, "", err
		}
		return c, "Serveur " + strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://"), nil
	}
	return nil, "", errors.New("source d'images inconnue")
}

// CheckFolder : le dossier contient-il un catalogue VM Factory ? Renvoie le nombre de modèles.
func CheckFolder(dir string) (int, error) {
	b, err := Folder{Root: dir}.Bytes("catalog.json")
	if err != nil {
		return 0, fmt.Errorf("pas de catalog.json dans ce dossier : publiez d'abord vos images (tools/vmfactory publish puis catalog), ou choisissez le dossier server/www du projet")
	}
	var cat struct {
		Templates []json.RawMessage `json:"templates"`
	}
	if json.Unmarshal(b, &cat) != nil {
		return 0, errors.New("catalog.json n'est pas un catalogue VM Factory")
	}
	return len(cat.Templates), nil
}

// FindFolder : dossier d'images à proposer au premier lancement : celui qui contient le lanceur
// (server/www/launcher/vmfactory-…) ou le dossier server/www du dossier courant.
func FindFolder() string {
	var cands []string
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		cands = append(cands, filepath.Dir(d), d)
	}
	if wd, err := os.Getwd(); err == nil {
		cands = append(cands, filepath.Join(wd, "server", "www"), wd)
	}
	for _, c := range cands {
		if _, err := os.Stat(filepath.Join(c, "catalog.json")); err == nil {
			return c
		}
	}
	return ""
}
