package ui

// Relais de l'onglet « Proxmox » (étape 2g.2).
//
// L'onglet affiche la page VM Factory du conteneur Proxmox DANS le lanceur. Le navigateur ne peut pas l'afficher
// directement : certificat privé du conteneur, page interdite dans un cadre (frame-ancestors), cookie de session
// d'un autre site. Le lanceur ouvre donc un second port local (127.0.0.1 seulement) qui relaie la page :
//   - vers le conteneur, en HTTPS, en n'acceptant QUE le certificat dont l'empreinte a été validée ;
//   - vers le navigateur : la page peut s'afficher dans le cadre du lanceur (et de lui seul), le cookie de session
//     est renommé (vmf_px_session) et seul lui est transmis au conteneur : aucun autre cookie de ce PC ne part.
// La page du conteneur garde toutes ses protections : connexion obligatoire, en-tête X-VMF sur l'API (une autre
// page web ouverte sur ce PC ne peut pas l'ajouter sans l'accord du conteneur, qui ne le donne pas).

import (
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"vmfactory/launcher/internal/fetch"
)

const relayCookie = "vmf_px_session" // nom du cookie de session côté navigateur (vmf_session côté conteneur)

type relay struct {
	mu        sync.Mutex
	addr      string // 127.0.0.1:port du relais
	key       string // adresse|empreinte du proxy en cache
	proxy     *httputil.ReverseProxy
	launchers []string // origines du lanceur autorisées à afficher la page dans un cadre
}

// StartRelay ouvre le port local du relais. launcherAddr : adresse de l'interface du lanceur (127.0.0.1:port).
func (s *Server) StartRelay(launcherAddr string) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(launcherAddr)
	rl := &relay{addr: ln.Addr().String(), launchers: []string{"http://127.0.0.1:" + port, "http://localhost:" + port}}
	s.mu.Lock()
	s.relay = rl
	s.mu.Unlock()
	srv := &http.Server{Handler: s.relayHandler(rl), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return nil
}

// relayURL : adresse du relais à afficher dans l'onglet, vide si l'onglet n'est pas réglé.
func (s *Server) relayURL() string {
	s.mu.Lock()
	rl := s.relay
	s.mu.Unlock()
	if rl == nil || proxmoxURL(s.Env.DataDir) == "" {
		return ""
	}
	return "http://" + rl.addr + "/"
}

func (s *Server) relayHandler(rl *relay) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Contre le « DNS rebinding » : seulement l'adresse exacte du relais
		if r.Host != rl.addr && r.Host != strings.Replace(rl.addr, "127.0.0.1", "localhost", 1) {
			http.Error(w, "hôte refusé", http.StatusForbidden)
			return
		}
		st, _ := fetch.LoadSettings(s.Env.DataDir)
		if st.Proxmox == "" {
			relayError(w, http.StatusNotFound, "Aucune adresse de VM Factory sur Proxmox n'est réglée : indiquez-la dans l'onglet « Proxmox ».")
			return
		}
		p, err := rl.get(st.Proxmox, st.ProxmoxPin)
		if err != nil {
			relayError(w, http.StatusBadGateway, err.Error())
			return
		}
		p.ServeHTTP(w, r)
	})
}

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
	tr := &http.Transport{Proxy: nil, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 90 * time.Second}
	if pin != "" {
		tr.TLSClientConfig = fetch.PinnedTLS(pin, "l'onglet « Proxmox » (« Modifier l'adresse »)")
	}
	frame := strings.Join(rl.launchers, " ")
	rl.proxy = &httputil.ReverseProxy{
		Transport: tr,
		Director: func(out *http.Request) {
			out.URL.Scheme, out.URL.Host = u.Scheme, u.Host
			out.Host = u.Host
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
			// La page peut s'afficher dans le cadre du lanceur, et seulement là
			if csp := h.Get("Content-Security-Policy"); csp != "" {
				h.Set("Content-Security-Policy", strings.Replace(csp, "frame-ancestors 'none'", "frame-ancestors "+frame, 1))
			}
			h.Del("X-Frame-Options")
			h.Del("Strict-Transport-Security") // le relais parle en http au navigateur (127.0.0.1 seulement)
			// Cookie de session : renommé, et sans « Secure » (entre le navigateur et le relais, rien ne sort du PC)
			cookies := resp.Cookies()
			h.Del("Set-Cookie")
			for _, c := range cookies {
				if c.Name != "vmf_session" {
					continue
				}
				c.Name, c.Secure, c.Domain = relayCookie, false, ""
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

// relayError : page d'erreur affichée dans l'onglet (texte échappé, sans script).
func relayError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!DOCTYPE html><html lang="fr"><meta charset="utf-8"><title>VM Factory sur Proxmox</title>`+
		`<body style="font-family:system-ui,sans-serif;background:#16181c;color:#e3e8ef;margin:0;padding:40px">`+
		`<h2 style="margin:0 0 12px;font-size:18px">VM Factory sur Proxmox</h2><p style="max-width:760px;line-height:1.5">%s</p></body></html>`,
		html.EscapeString(msg))
}
