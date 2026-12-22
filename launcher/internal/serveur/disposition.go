package serveur

// Disposition des blocs de la page, propre à chaque compte et à chaque serveur (étape 2e).
//
//   - GET  /api/disposition?srv=…    la disposition du compte connecté pour ce serveur (null : par défaut) ;
//   - POST /api/disposition          {"srv": …, "disposition": {...}} l'enregistre, {"disposition": null} revient
//     au défaut ; avec "tous": true, la même disposition pour tous les serveurs du compte.
//
// La disposition dit seulement dans quel ordre et dans quelle zone sont les blocs, et lesquels sont masqués. Elle
// est propre à chaque compte et à chaque serveur Proxmox (étape 2e.2), écrite dans
// <données>/dispositions/<empreinte>.json (droits 600). Le serveur vérifie sa forme : des zones connues, des
// identifiants courts ; il ne l'interprète pas (c'est la page qui l'applique).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
)

// Layout : ordre des blocs par zone, et blocs masqués.
type Layout struct {
	Version int                 `json:"version"`
	Zones   map[string][]string `json:"zones"`
	Hidden  []string            `json:"masques"`
	Left    int                 `json:"gauche_px,omitempty"` // largeur de la colonne de gauche réglée à la main (0 = par défaut)
	Equal   bool                `json:"egales,omitempty"`    // deux colonnes de même largeur
}

// Zones connues de la page : jauges, bandeau du haut, colonnes et bandeau du bas de « Mes VM », cases de l'audit.
var layoutZones = map[string]bool{"jauges": true, "haut": true, "gauche": true, "droite": true, "bas": true, "audit": true}

var reBlockID = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

const maxLayoutBytes = 8 << 10

// Check : forme attendue (rien d'autre n'est accepté ni enregistré).
func (l Layout) Check() error {
	if l.Version != 1 {
		return errors.New("version de disposition inconnue")
	}
	n := 0
	for z, ids := range l.Zones {
		if !layoutZones[z] {
			return fmt.Errorf("zone inconnue : %q", z)
		}
		for _, id := range ids {
			if !reBlockID.MatchString(id) {
				return fmt.Errorf("bloc invalide : %q", id)
			}
			n++
		}
	}
	for _, id := range l.Hidden {
		if !reBlockID.MatchString(id) {
			return fmt.Errorf("bloc masqué invalide : %q", id)
		}
	}
	if l.Left != 0 && (l.Left < 280 || l.Left > 1200) {
		return errors.New("largeur de colonne invalide")
	}
	if n > 100 || len(l.Hidden) > 100 {
		return errors.New("disposition trop longue")
	}
	return nil
}

// layoutFile : fichier de la disposition d'un compte sur un serveur Proxmox (nom tiré de l'empreinte du compte et
// de l'identifiant du serveur : aucun caractère de ces noms n'arrive dans le chemin).
func (s *Server) layoutFile(account, srv string) string {
	h := sha256.Sum256([]byte("vmfactory-disposition:" + account + "\x00" + srv))
	return filepath.Join(s.DataDir, "dispositions", hex.EncodeToString(h[:8])+".json")
}

// legacyLayoutFile : disposition de l'étape 2e.1, commune à tous les serveurs d'un compte. À la première lecture,
// elle est recopiée pour chaque serveur, puis supprimée.
func (s *Server) legacyLayoutFile(account string) string {
	h := sha256.Sum256([]byte("vmfactory-disposition:" + account))
	return filepath.Join(s.DataDir, "dispositions", hex.EncodeToString(h[:8])+".json")
}

func readLayout(file string) (*Layout, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	var x Layout
	if json.Unmarshal(b, &x) != nil || x.Check() != nil {
		return nil, true
	}
	return &x, true
}

func writeLayout(file string, l *Layout) error {
	if l == nil { // retour à la disposition par défaut
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(l)
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// migrateLayout : recopie l'ancienne disposition commune pour chaque serveur qui n'a pas encore la sienne.
func (s *Server) migrateLayout(account string) {
	old := s.legacyLayoutFile(account)
	l, found := readLayout(old)
	if !found {
		return
	}
	if l != nil {
		for _, p := range s.list() {
			if _, has := readLayout(s.layoutFile(account, p.ID)); !has {
				if writeLayout(s.layoutFile(account, p.ID), l) != nil {
					return // on réessaiera à la prochaine lecture
				}
			}
		}
	}
	_ = os.Remove(old)
}

// layoutHandler : GET /api/disposition?srv=… et POST /api/disposition {"srv", "disposition", "tous"}.
// « tous » : la même disposition pour tous les serveurs du compte.
func (s *Server) layoutHandler(w http.ResponseWriter, r *http.Request, account string) {
	if s.DataDir == "" {
		writeErr(w, http.StatusInternalServerError, "dossier des données inconnu")
		return
	}
	if r.Method == http.MethodGet {
		p, ok := s.find(r.URL.Query().Get("srv"))
		if !ok {
			writeErr(w, http.StatusNotFound, "serveur inconnu")
			return
		}
		s.migrateLayout(account)
		l, _ := readLayout(s.layoutFile(account, p.ID))
		writeJSON(w, map[string]interface{}{"disposition": l})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxLayoutBytes)
	var f struct {
		Srv    string  `json:"srv"`
		Layout *Layout `json:"disposition"`
		All    bool    `json:"tous"`
	}
	if err := readJSON(w, r, &f); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if f.Layout != nil {
		if err := f.Layout.Check(); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	targets := []Proxmox{}
	if f.All {
		targets = s.list()
	} else if p, ok := s.find(f.Srv); ok {
		targets = append(targets, p)
	} else {
		writeErr(w, http.StatusNotFound, "serveur inconnu")
		return
	}
	s.migrateLayout(account)
	for _, p := range targets {
		if err := writeLayout(s.layoutFile(account, p.ID), f.Layout); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, map[string]interface{}{"ok": true, "serveurs": len(targets)})
}
