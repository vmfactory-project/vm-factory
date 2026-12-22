package ui

// Onglet « Proxmox » du lanceur (étape 2g.3) : la page VM Factory du conteneur, dessinée DANS le lanceur.
//
// Pas de cadre ni de seconde page : le lanceur reprend le contenu de la page du conteneur (serveur.PageParts :
// styles, contenu, script) et l'affiche dans son propre document, isolé (shadow DOM), sous son propre en-tête.
// Le conteneur ne fournit plus que les DONNÉES, par un relais sur l'adresse même du lanceur :
//
//   GET  /px/page.css, /px/page.html, /px/page.js   les trois parties de la page (embarquées dans le lanceur)
//   *    /px/api/...                               relayé vers <conteneur>/api/... (jeton du lanceur obligatoire)
//
// Le relais n'accepte QUE le certificat dont l'empreinte a été validée (onglet « Proxmox », premier réglage).
// Le cookie de session du conteneur est renommé (vmf_px_session) et limité aux chemins /px/ ; seul lui part vers
// le conteneur : aucun autre cookie de ce PC. La page garde toutes ses protections (connexion, en-tête X-VMF).

import (
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/serveur"
)

const relayCookie = "vmf_px_session" // nom du cookie de session côté navigateur (vmf_session côté conteneur)

type relay struct {
	mu    sync.Mutex
	key   string // adresse|empreinte du proxy en cache
	proxy *httputil.ReverseProxy
}

// pxPage sert les trois parties de la page du conteneur (sans jeton : rien de personnel, rien d'actif sans l'API).
func (s *Server) pxPage(w http.ResponseWriter, r *http.Request) {
	css, body, js, err := serveur.PageParts()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Path {
	case "/px/page.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write([]byte(css))
	case "/px/page.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	case "/px/head.css":
		h, err := serveur.PageHeadCSS()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write([]byte(h))
	case "/px/en.json":
		b, err := serveur.PageEnglish()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	case "/px/page.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write([]byte(js))
	default:
		http.NotFound(w, r)
	}
}

// pxAPI relaie /px/api/... vers le conteneur réglé dans l'onglet « Proxmox ».
func (s *Server) pxAPI(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Token") != s.Token { // une autre page web ouverte sur ce PC n'a pas ce jeton
		http.Error(w, `{"erreur":"jeton invalide"}`, http.StatusUnauthorized)
		return
	}
	st, _ := fetch.LoadSettings(s.Env.DataDir)
	if st.Via() == fetch.ViaPC { // « Depuis ce PC » : le serveur intégré au lanceur répond lui-même
		px, err := s.localProxmox()
		if err != nil {
			relayError(w, http.StatusInternalServerError, "serveurs Proxmox de ce PC illisibles : "+err.Error())
			return
		}
		in := r.Clone(r.Context())
		in.URL.Path, in.URL.RawPath = strings.TrimPrefix(r.URL.Path, "/px"), ""
		in.Header.Del("X-Token")
		in.Header.Del("Cookie")
		px.ServeHTTP(w, in)
		return
	}
	if st.Proxmox == "" {
		relayError(w, http.StatusNotFound, "aucune adresse de VM Factory sur Proxmox n'est réglée")
		return
	}
	s.mu.Lock()
	if s.relay == nil {
		s.relay = &relay{}
	}
	rl := s.relay
	s.mu.Unlock()
	p, err := rl.get(st.Proxmox, st.ProxmoxPin)
	if err != nil {
		relayError(w, http.StatusBadGateway, err.Error())
		return
	}
	p.ServeHTTP(w, r)
}

// localProxmox : serveur VM Factory intégré, ouvert à la première utilisation (rien ne tourne en mode « Local » seul).
func (s *Server) localProxmox() (http.Handler, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pxHandler == nil {
		px, errs := serveur.OpenLocal(filepath.Join(s.Env.DataDir, "proxmox"))
		if px == nil {
			return nil, errs[0]
		}
		for _, e := range errs {
			if s.Env.Log != nil {
				s.Env.Log("serveur Proxmox ignoré : %v", e)
			}
		}
		s.pxLocal, s.pxHandler = px, px.Handler()
	}
	return s.pxHandler, nil
}

// proxmoxBusy : opération en cours sur un Proxmox piloté depuis ce PC (elle s'arrêterait avec le lanceur).
func (s *Server) proxmoxBusy() bool {
	s.mu.Lock()
	px := s.pxLocal
	s.mu.Unlock()
	return px != nil && px.Jobs.Running()
}

// relayConfigured : l'onglet « Proxmox » a-t-il une adresse ?
func (s *Server) relayConfigured() bool { return proxmoxURL(s.Env.DataDir) != "" }

// get : proxy vers cette adresse, avec ce certificat (recréé si le réglage a changé).
func (rl *relay) get(target, pin string) (*httputil.ReverseProxy, error) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.proxy != nil && rl.key == target+"|"+pin {
		return rl.proxy, nil
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("adresse de VM Factory sur Proxmox invalide : réglez-la de nouveau dans l'onglet « Proxmox »")
	}
	// Conteneur injoignable (Tailscale ou VPN coupé…) : réponse en quelques secondes, pas après le délai du système
	tr := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 90 * time.Second}
	if pin != "" {
		tr.TLSClientConfig = fetch.PinnedTLS(pin, "l'onglet « Proxmox » (« Changer l'adresse »)")
	}
	rl.proxy = &httputil.ReverseProxy{
		Transport: tr,
		Director: func(out *http.Request) {
			out.URL.Scheme, out.URL.Host = u.Scheme, u.Host
			out.URL.Path = strings.TrimPrefix(out.URL.Path, "/px") // /px/api/... -> /api/...
			out.URL.RawPath = ""
			out.Host = u.Host
			out.Header.Del("X-Token") // le jeton du lanceur reste dans le lanceur
			// Seul le cookie de session du relais part vers le conteneur, sous son vrai nom
			c, err := out.Cookie(relayCookie)
			out.Header.Del("Cookie")
			if err == nil {
				out.AddCookie(&http.Cookie{Name: "vmf_session", Value: c.Value})
			}
			out.Header.Del("Origin")
			out.Header.Del("Referer")
		},
		ModifyResponse: func(resp *http.Response) error {
			h := resp.Header
			h.Del("Strict-Transport-Security") // le lanceur parle en http au navigateur (127.0.0.1 seulement)
			// Cookie de session : renommé, limité à /px/, sans « Secure » (entre le navigateur et le lanceur, rien ne sort du PC)
			cookies := resp.Cookies()
			h.Del("Set-Cookie")
			for _, c := range cookies {
				if c.Name != "vmf_session" {
					continue
				}
				c.Name, c.Secure, c.Domain, c.Path = relayCookie, false, "", "/px/"
				h.Add("Set-Cookie", c.String())
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			msg := "VM Factory sur Proxmox ne répond pas (" + target + ") : vérifiez que le conteneur est allumé et que ce PC le " +
				"joint (réseau local, Tailscale ou autre VPN). Détail : " + err.Error()
			if strings.Contains(err.Error(), "empreinte") {
				msg = err.Error()
			}
			relayError(w, http.StatusBadGateway, msg)
		},
	}
	rl.key = target + "|" + pin
	return rl.proxy, nil
}

// relayError : erreur au format de l'API du conteneur ({"erreur": …}), affichée par la page.
func relayError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	writeJSON(w, map[string]string{"erreur": msg})
}
