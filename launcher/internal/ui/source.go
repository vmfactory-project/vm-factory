package ui

// Réglages « Source des images » et « VM Factory sur Proxmox » (étape 2g).
//
//   GET  /api/source            réglages actuels, source en cours, dossier d'images proposé
//   POST /api/source/tester     {mode, dossier, url} : vérifie sans rien enregistrer (catalogue, certificat)
//   POST /api/source            {mode, dossier, url, empreinte} : enregistre et change de source sans redémarrer
//   POST /api/source/proxmox/tester {url} : certificat et réponse de VM Factory sur Proxmox (rien n'est enregistré)
//   POST /api/source/proxmox    {url, empreinte} : adresse de VM Factory sur Proxmox (onglet « Proxmox » ; vide = retirée)

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"vmfactory/launcher/internal/fetch"
)

func (s *Server) sourceLabel() string { s.mu.Lock(); defer s.mu.Unlock(); return s.ServerURL }

func (s *Server) sourceGet(w http.ResponseWriter, r *http.Request) {
	cur, _ := fetch.LoadSettings(s.Env.DataDir)
	writeJSON(w, map[string]any{
		"reglages": cur, "actif": s.sourceLabel(), "impose": s.SourceForced, "propose": fetch.FindFolder(),
	})
}

type sourceReq struct {
	Mode   string `json:"mode"`
	Folder string `json:"dossier"`
	URL    string `json:"url"`
	Pin    string `json:"empreinte"`
}

func (s *Server) sourceTest(w http.ResponseWriter, r *http.Request) {
	var q sourceReq
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&q) != nil {
		fail(w, 400, errors.New("requête invalide"))
		return
	}
	switch q.Mode {
	case "dossier":
		n, err := fetch.CheckFolder(q.Folder)
		if err != nil {
			fail(w, 400, err)
			return
		}
		writeJSON(w, map[string]any{"modeles": n})
	case "serveur":
		p := fetch.Probe(q.URL)
		if p.Error != "" {
			fail(w, 400, errors.New(p.Error))
			return
		}
		writeJSON(w, p)
	default:
		fail(w, 400, errors.New("source inconnue"))
	}
}

func (s *Server) sourceSet(w http.ResponseWriter, r *http.Request) {
	var q sourceReq
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&q) != nil {
		fail(w, 400, errors.New("requête invalide"))
		return
	}
	if s.Source == nil {
		fail(w, 500, errors.New("source des images non modifiable"))
		return
	}
	if s.busy() {
		fail(w, 409, errors.New("une opération est en cours : attendez la fin avant de changer de source d'images"))
		return
	}
	cur, _ := fetch.LoadSettings(s.Env.DataDir)
	next := fetch.Settings{Mode: q.Mode, Proxmox: cur.Proxmox, ProxmoxPin: cur.ProxmoxPin, ProxmoxVia: cur.ProxmoxVia}
	if q.Mode == "dossier" {
		next.Folder = q.Folder
	} else {
		next.URL, next.Pin = q.URL, q.Pin
	}
	src, label, err := fetch.Build(next)
	if err != nil {
		fail(w, 400, err)
		return
	}
	b, err := src.Bytes("catalog.json")
	if err != nil {
		fail(w, 400, fmt.Errorf("catalogue illisible : %v", err))
		return
	}
	var cat struct {
		Templates []json.RawMessage `json:"templates"`
	}
	if json.Unmarshal(b, &cat) != nil {
		fail(w, 400, errors.New("ce n'est pas un catalogue VM Factory"))
		return
	}
	if q.Mode == "dossier" {
		next.Folder = label[len("Dossier "):] // chemin complet
	}
	if err := fetch.SaveSettings(s.Env.DataDir, next); err != nil {
		fail(w, 500, err)
		return
	}
	s.Source.Set(src)
	s.mu.Lock()
	s.ServerURL = label
	s.SourceForced = false
	s.mu.Unlock()
	if err := s.Env.ReloadCatalog(); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"actif": label, "modeles": len(cat.Templates)})
}

func (s *Server) sourceProxmox(w http.ResponseWriter, r *http.Request) {
	var q struct {
		URL string `json:"url"`
		Pin string `json:"empreinte"`
	}
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&q) != nil {
		fail(w, 400, errors.New("requête invalide"))
		return
	}
	cur, _ := fetch.LoadSettings(s.Env.DataDir)
	if q.URL == "" {
		cur.Proxmox, cur.ProxmoxPin, cur.ProxmoxVia = "", "", fetch.ViaPC
	} else {
		u, err := fetch.CheckURL(q.URL)
		if err != nil {
			fail(w, 400, err)
			return
		}
		if !strings.HasPrefix(u, "https://") {
			fail(w, 400, errors.New("adresse invalide : elle doit commencer par https:// (ex. https://192.0.2.50)"))
			return
		}
		// Vérification avant d'enregistrer : la page répond, avec le certificat validé par l'utilisateur
		p := fetch.ProbeProxmox(u)
		if p.Error != "" {
			fail(w, 400, errors.New(p.Error))
			return
		}
		pin := ""
		if !p.Trusted {
			if q.Pin == "" || !strings.EqualFold(strings.ReplaceAll(q.Pin, ":", ""), strings.ReplaceAll(p.Fingerprint, ":", "")) {
				fail(w, 400, errors.New("l'empreinte du certificat a changé depuis le test : testez de nouveau et comparez-la"))
				return
			}
			pin = p.Fingerprint
		}
		cur.Proxmox, cur.ProxmoxPin, cur.ProxmoxVia = u, pin, fetch.ViaContainer
	}
	if err := fetch.SaveSettings(s.Env.DataDir, cur); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"proxmox": cur.Proxmox, "relais": cur.Proxmox != ""})
}

// sourceProxmoxVia : POST /api/source/proxmox/via {via: "pc"|"conteneur"} : qui parle à Proxmox.
func (s *Server) sourceProxmoxVia(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Via string `json:"via"`
	}
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&q) != nil ||
		(q.Via != fetch.ViaPC && q.Via != fetch.ViaContainer) {
		fail(w, 400, errors.New("requête invalide"))
		return
	}
	cur, _ := fetch.LoadSettings(s.Env.DataDir)
	cur.ProxmoxVia = q.Via
	if err := fetch.SaveSettings(s.Env.DataDir, cur); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"via": cur.Via()})
}

func (s *Server) sourceProxmoxTest(w http.ResponseWriter, r *http.Request) {
	var q struct {
		URL string `json:"url"`
	}
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&q) != nil {
		fail(w, 400, errors.New("requête invalide"))
		return
	}
	p := fetch.ProbeProxmox(q.URL)
	if p.Error != "" {
		fail(w, 400, errors.New(p.Error))
		return
	}
	writeJSON(w, p)
}
