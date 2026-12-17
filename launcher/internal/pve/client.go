package pve

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Client : connexion à l'API d'un nœud Proxmox.
type Client struct {
	cfg  Config
	http *http.Client
	// Wait : pause entre deux interrogations d'une tâche ou de l'agent (modifiable par les tests).
	Wait time.Duration
	// Session administrateur (AdminLogin) : à la place du jeton, le temps d'une préparation. Jamais enregistrée.
	ticket, csrf string
}

// New prépare la connexion. Rien n'est envoyé au serveur avant le premier appel.
//
// Le certificat de Proxmox est autosigné : au lieu de désactiver la vérification TLS, on compare son
// empreinte SHA-256 à celle du fichier de configuration (« épinglage »). Une autre empreinte = connexion refusée.
func New(cfg Config) *Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		// 15 s pour établir la connexion : un serveur injoignable est signalé vite (et non après plusieurs minutes)
		DialContext:         (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 15 * time.Second,
		TLSClientConfig: &tls.Config{
			// La vérification habituelle (autorité de certification) est remplacée par VerifyConnection ci-dessous.
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return fmt.Errorf("le serveur n'a présenté aucun certificat")
				}
				got := Fingerprint(cs.PeerCertificates[0].Raw)
				if cfg.Fingerprint == "" {
					return fmt.Errorf("empreinte du certificat Proxmox absente du fichier de configuration.\n"+
						"Empreinte présentée par le serveur : %s\n"+
						"Comparez-la avec celle de Proxmox (Nœud > Système > Certificats > pve-ssl.pem > Voir le certificat),\n"+
						"puis, si elles sont identiques, ajoutez : fingerprint = \"%s\"", got, got)
				}
				if normFP(got) != normFP(cfg.Fingerprint) {
					return fmt.Errorf("empreinte du certificat différente de celle attendue (attendue %s, reçue %s) : "+
						"mauvais serveur, ou certificat renouvelé (mettre à jour fingerprint)", cfg.Fingerprint, got)
				}
				return nil
			},
		},
	}
	return &Client{cfg: cfg, http: &http.Client{Transport: tr, Timeout: 10 * time.Minute}, Wait: 2 * time.Second}
}

// Config renvoie la configuration utilisée.
func (c *Client) Config() Config { return c.cfg }

// Fingerprint : empreinte SHA-256 d'un certificat, au format de Proxmox (AA:BB:…).
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func normFP(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
}

// Raw : requête brute vers l'API (lectures de contrôle).
func (c *Client) Raw(method, path string, params url.Values) (json.RawMessage, error) {
	return c.call(method, path, params)
}

// call envoie une requête à l'API et renvoie le champ « data » de la réponse.
// GET et DELETE : paramètres dans l'adresse ; POST et PUT : paramètres dans le corps (formulaire).
func (c *Client) call(method, path string, params url.Values) (json.RawMessage, error) {
	// Agent invité : une seule question à la fois par VM (tous les clients de ce serveur confondus). Proxmox parle à
	// l'agent par un canal unique ; des questions croisées (tableau de bord, vérification, onglet Résumé de Proxmox)
	// ont fait perdre l'agent à des VM du Proxmox d'essai (17/12).
	if i := strings.Index(path, "/agent/"); i > 0 {
		unlock := agentLock(c.cfg.URL, path[:i])
		defer unlock()
		start := time.Now()
		data, err := c.rawCall(method, path, params)
		traceAgent(method, path, start, err)
		return data, err
	}
	return c.rawCall(method, path, params)
}

func (c *Client) rawCall(method, path string, params url.Values) (json.RawMessage, error) {
	u := strings.TrimRight(c.cfg.URL, "/") + "/api2/json" + path
	var body io.Reader
	if len(params) > 0 && (method == http.MethodGet || method == http.MethodDelete) {
		u += "?" + params.Encode()
	} else if len(params) > 0 {
		body = strings.NewReader(params.Encode())
	}
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return c.send(req)
}

// ErrReadOnly : écriture refusée, le serveur est en lecture seule dans VM Factory.
var ErrReadOnly = errors.New("serveur en lecture seule dans VM Factory : aucune VM n'y est créée ni modifiée " +
	"(pour changer : menu des serveurs, « Lecture seule »)")

func (c *Client) send(req *http.Request) (json.RawMessage, error) {
	// Garde-fou de la lecture seule, au plus bas niveau : quel que soit le chemin suivi dans le code, le jeton
	// d'un serveur en lecture seule n'envoie que des lectures. La session administrateur (ticket) n'est pas
	// concernée : elle sert à régler les droits, à la demande de l'utilisateur.
	if c.cfg.ReadOnly && c.ticket == "" && req.Method != http.MethodGet {
		return nil, ErrReadOnly
	}
	switch {
	case c.ticket != "": // session administrateur (droits.go) : cookie + jeton anti-CSRF pour les écritures
		req.AddCookie(&http.Cookie{Name: "PVEAuthCookie", Value: c.ticket})
		if req.Method != http.MethodGet {
			req.Header.Set("CSRFPreventionToken", c.csrf)
		}
	case c.cfg.TokenID != "":
		req.Header.Set("Authorization", "PVEAPIToken="+c.cfg.TokenID+"="+c.cfg.TokenSecret)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Proxmox injoignable (%s) : %w", c.cfg.URL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	var out struct {
		Data   json.RawMessage   `json:"data"`
		Errors map[string]string `json:"errors"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode/100 != 2 {
		// Proxmox met la raison dans la ligne d'état (ex. « 403 Permission check failed (/vms/8000, VM.Allocate) »)
		msg := fmt.Sprintf("%s %s : %s", req.Method, req.URL.Path, resp.Status)
		for k, v := range out.Errors {
			msg += fmt.Sprintf(" ; %s : %s", k, strings.TrimSpace(v))
		}
		return nil, &APIError{Status: resp.StatusCode, Msg: msg}
	}
	return out.Data, nil
}

// APIError : refus de l'API (droit manquant, paramètre invalide, agent invité absent…).
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return "API Proxmox : " + e.Msg }

// do envoie la requête et, si l'API répond par une tâche (UPID), attend sa fin.
func (c *Client) do(method, path string, params url.Values, timeout time.Duration) error {
	data, err := c.call(method, path, params)
	if err != nil {
		return err
	}
	return c.waitIfTask(data, timeout)
}

func (c *Client) waitIfTask(data json.RawMessage, timeout time.Duration) error {
	var upid string
	if json.Unmarshal(data, &upid) == nil && strings.HasPrefix(upid, "UPID:") {
		return c.WaitTask(upid, timeout)
	}
	return nil
}

// WaitTask attend la fin d'une tâche Proxmox (clonage, démarrage…) et renvoie son erreur éventuelle.
func (c *Client) WaitTask(upid string, timeout time.Duration) error {
	path := "/nodes/" + url.PathEscape(c.cfg.Node) + "/tasks/" + url.PathEscape(upid)
	end := time.Now().Add(timeout)
	for {
		data, err := c.call(http.MethodGet, path+"/status", nil)
		if err != nil {
			return err
		}
		var st struct {
			Status     string `json:"status"`
			ExitStatus string `json:"exitstatus"`
		}
		if err := json.Unmarshal(data, &st); err != nil {
			return fmt.Errorf("état de tâche illisible : %w", err)
		}
		if st.Status == "stopped" {
			if st.ExitStatus == "OK" {
				return nil
			}
			return fmt.Errorf("tâche Proxmox en échec (%s)%s", st.ExitStatus, c.taskLog(path))
		}
		if time.Now().After(end) {
			return fmt.Errorf("tâche Proxmox toujours en cours après %s (%s)", timeout, upid)
		}
		time.Sleep(c.Wait)
	}
}

// taskLog : dernières lignes du journal d'une tâche, pour expliquer un échec.
func (c *Client) taskLog(path string) string {
	data, err := c.call(http.MethodGet, path+"/log", url.Values{"start": {"0"}, "limit": {"500"}})
	if err != nil {
		return ""
	}
	var lines []struct {
		T string `json:"t"`
	}
	if json.Unmarshal(data, &lines) != nil || len(lines) == 0 {
		return ""
	}
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("\n    " + l.T)
	}
	return " :" + b.String()
}

// upload envoie un fichier en « multipart/form-data » (envoi d'une ISO sur un stockage).
func (c *Client) upload(path string, fields map[string]string, fileField, fileName string, data []byte) (json.RawMessage, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	part, err := w.CreateFormFile(fileField, fileName)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(c.cfg.URL, "/")+"/api2/json"+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	return c.send(req)
}

var agentLocks sync.Map // « adresse du serveur + chemin de la VM » -> *sync.Mutex

// agentLock réserve le canal de l'agent invité d'une VM ; la fonction rendue le libère.
func agentLock(server, vm string) func() {
	m, _ := agentLocks.LoadOrStore(server+vm, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// traceAgent : avec VMF_TRACE_AGENT=1, chaque question à un agent invité est écrite dans le terminal du serveur
// (heure, chemin, durée, erreur), pour comprendre un agent qui décroche. Aucun secret n'y figure.
func traceAgent(method, path string, start time.Time, err error) {
	if os.Getenv("VMF_TRACE_AGENT") != "1" {
		return
	}
	res := "ok"
	if err != nil {
		res = err.Error()
	}
	fmt.Fprintf(os.Stderr, "%s agent %s %s (%d ms) : %s\n", start.Format("15:04:05.000"), method, path, time.Since(start).Milliseconds(), res)
}
