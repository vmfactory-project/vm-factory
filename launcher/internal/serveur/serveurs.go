package serveur

// Ajout et retrait de serveurs Proxmox depuis la page (étape 2c).
//
// Ajouter un serveur se fait en deux temps, pour que l'utilisateur garde la main sur la confiance :
//  1. « Vérifier » : le serveur VM Factory lit l'empreinte du certificat du Proxmox (sans lui faire confiance),
//     puis, avec cette empreinte et le jeton, découvre ses nœuds, stockages, ponts et pools ;
//  2. « Ajouter » : l'utilisateur a comparé l'empreinte avec celle que montre Proxmox et choisi les réglages ;
//     la connexion est revérifiée avec l'empreinte confirmée, puis le fichier <données>/serveurs/<id>.toml est écrit.

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"vmfactory/launcher/internal/pve"
)

type serverForm struct {
	Name        string `json:"nom"`
	URL         string `json:"url"`
	TokenID     string `json:"jeton"`
	Secret      string `json:"secret"`
	Fingerprint string `json:"empreinte"`
	Node        string `json:"noeud"`
	Pool        string `json:"pool"`
	VMStorage   string `json:"stockage_vm"`
	ISOStorage  string `json:"stockage_iso"`
	Bridge      string `json:"pont"`
	VMIDMin     int    `json:"vmid_min"`
	VMIDMax     int    `json:"vmid_max"`
	ModelUser   string `json:"compte_modele"`
	ReadOnly    bool   `json:"lecture_seule"` // case « Lecture seule » : VM Factory ne fera que lire ce serveur
}

func (f serverForm) config() pve.Config {
	c := pve.Config{
		Name: strings.TrimSpace(f.Name), URL: strings.TrimRight(strings.TrimSpace(f.URL), "/"),
		TokenID: strings.TrimSpace(f.TokenID), TokenSecret: strings.TrimSpace(f.Secret),
		Fingerprint: strings.TrimSpace(f.Fingerprint), Node: f.Node, Pool: f.Pool,
		VMStorage: f.VMStorage, ISOStorage: f.ISOStorage, WANBridge: f.Bridge,
		VMIDMin: f.VMIDMin, VMIDMax: f.VMIDMax, ModelUser: strings.TrimSpace(f.ModelUser), ReadOnly: f.ReadOnly,
	}
	c.SetDefaults()
	return c
}

// probeServer : étape 1. Renvoie l'empreinte et, si le jeton fonctionne, ce que le serveur propose.
// Le secret n'est jamais renvoyé à la page.
func (s *Server) probeServer(w http.ResponseWriter, r *http.Request, _ string) {
	var f serverForm
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := f.config()
	fp, err := pve.ProbeFingerprint(cfg.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg.Fingerprint = fp
	out := map[string]interface{}{"empreinte": fp}
	if cfg.TokenID == "" && cfg.TokenSecret == "" { // méthode A : seulement l'empreinte, la suite avec le compte root
		writeJSON(w, out)
		return
	}
	if !strings.Contains(cfg.TokenID, "!") || cfg.TokenSecret == "" {
		writeErr(w, http.StatusBadRequest, "indiquez l'identifiant du jeton (ex. vmfactory@pve!serveur) et son secret")
		return
	}
	if d, err := pve.New(cfg).Discover(); err != nil {
		out["erreur"] = err.Error() // empreinte lue, mais jeton refusé (ou autre) : la page affiche les deux
	} else {
		out["decouverte"] = d
	}
	writeJSON(w, out)
}

var reSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slug : identifiant de fichier tiré du nom affiché (« Mon-Serveur » -> « mon-serveur »).
func slug(name string) string {
	r := strings.NewReplacer("à", "a", "â", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i",
		"ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c")
	s := strings.Trim(reSlug.ReplaceAllString(r.Replace(strings.ToLower(name)), "-"), "-")
	if len(s) > 40 {
		s = s[:40]
	}
	if s == "" {
		s = "serveur"
	}
	return s
}

// addServer : étape 2. Vérifie la connexion avec l'empreinte confirmée, puis enregistre et ajoute le serveur.
func (s *Server) addServer(w http.ResponseWriter, r *http.Request, _ string) {
	var f serverForm
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := f.config()
	if cfg.Name == "" {
		writeErr(w, http.StatusBadRequest, "donnez un nom à ce serveur (ex. Atelier)")
		return
	}
	if cfg.Fingerprint == "" {
		writeErr(w, http.StatusBadRequest, "empreinte du certificat absente : cliquez d'abord sur « Vérifier la connexion »")
		return
	}
	if err := cfg.Check(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := s.duplicate(cfg); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	id, err := s.saveServer(cfg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]string{"id": id})
}

// duplicate : deux serveurs ne doivent pas partager la même adresse et le même nœud.
func (s *Server) duplicate(cfg pve.Config) string {
	for _, p := range s.list() {
		pc := p.Client.Config()
		if pc.URL == cfg.URL && pc.Node == cfg.Node {
			return fmt.Sprintf("ce serveur est déjà déclaré sous le nom « %s »", pc.Name)
		}
	}
	return ""
}

// saveServer vérifie la connexion avec le jeton, écrit <données>/serveurs/<id>.toml et ajoute le serveur.
func (s *Server) saveServer(cfg pve.Config) (string, error) {
	if s.DataDir == "" {
		return "", errors.New("dossier des données inconnu")
	}
	c := pve.New(cfg)
	if _, err := c.Version(); err != nil { // l'empreinte confirmée et le jeton sont-ils bons ?
		return "", err
	}
	if _, err := c.Guests(); err != nil {
		return "", errors.New("jeton accepté, mais liste des VM illisible : " + err.Error())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	id := slug(cfg.Name)
	for n := 2; ; n++ {
		used := false
		for _, p := range s.Servers {
			used = used || p.ID == id
		}
		if _, err := os.Stat(filepath.Join(s.DataDir, "serveurs", id+".toml")); err == nil {
			used = true
		}
		if !used {
			break
		}
		id = fmt.Sprintf("%s-%d", slug(cfg.Name), n)
	}
	if err := pve.WriteConfig(filepath.Join(s.DataDir, "serveurs", id+".toml"), cfg); err != nil {
		return "", err
	}
	s.Servers = append(s.Servers, Proxmox{ID: id, Client: c})
	return id, nil
}

// removeServer : retire un serveur de la page (son fichier est supprimé). Rien n'est touché sur le Proxmox :
// ses VM, son compte et son jeton restent en place (à supprimer à la main dans Proxmox).
func (s *Server) removeServer(w http.ResponseWriter, r *http.Request, _ string) {
	var f struct {
		ID string `json:"id"`
	}
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.Servers {
		if p.ID != f.ID {
			continue
		}
		if s.DataDir != "" {
			err := os.Remove(filepath.Join(s.DataDir, "serveurs", p.ID+".toml"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		// Aucune trace du serveur retiré : ses dispositions (tous les comptes) partent avec lui
		if s.DataDir != "" {
			for _, acc := range append(s.Accounts.Names(), LocalAccount) {
				_ = os.Remove(s.layoutFile(acc, p.ID))
			}
		}
		s.Servers = append(s.Servers[:i:i], s.Servers[i+1:]...)
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	writeErr(w, http.StatusNotFound, "serveur inconnu")
}
