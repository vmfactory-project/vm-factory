// Package fetch télécharge le catalogue et les disques depuis le serveur interne en HTTPS.
// Le certificat racine de l'établissement est embarqué dans le programme (ca.pem) : l'étudiant
// n'a rien à installer dans Windows pour que le lanceur fasse confiance au serveur.
package fetch

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed ca.pem
var embeddedCA []byte

type Client struct {
	Base string // https://vmfactory.labo.internal
	HTTP *http.Client
}

// New construit un client. caFile (optionnel) remplace le CA embarqué ; insecure ne doit servir qu'aux tests.
func New(base, caFile string, insecure bool) (*Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	ca := embeddedCA
	if caFile != "" {
		if ca, err = os.ReadFile(caFile); err != nil {
			return nil, err
		}
	}
	if len(strings.TrimSpace(string(ca))) > 0 && !pool.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("certificat racine illisible (ca.pem)")
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, InsecureSkipVerify: insecure, MinVersion: tls.VersionTLS12},
		Proxy:           http.ProxyFromEnvironment,
		// PC sans réseau : abandonner vite (mode hors ligne) au lieu d'attendre le délai du système (20 s et plus)
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Transport: tr}}, nil
}

func (c *Client) url(rel string) string {
	if strings.HasPrefix(rel, "http://") || strings.HasPrefix(rel, "https://") {
		return rel
	}
	return c.Base + "/" + strings.TrimLeft(rel, "/")
}

func (c *Client) Bytes(rel string) ([]byte, error) {
	r, err := c.HTTP.Get(c.url(rel))
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s : HTTP %d", rel, r.StatusCode)
	}
	return io.ReadAll(io.LimitReader(r.Body, 64<<20))
}

func (c *Client) JSON(rel string, v any) error {
	b, err := c.Bytes(rel)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Progress est appelé régulièrement : octets reçus, total (0 si inconnu).
type Progress func(done, total int64)

// ErrCanceled : téléchargement arrêté à la demande de l'élève (bouton « Annuler le téléchargement »).
var ErrCanceled = errors.New("téléchargement annulé")

// Download télécharge vers dest avec reprise (dest.part + en-tête Range) et vérifie le SHA256.
// Si dest existe déjà avec le bon hash, rien n'est retéléchargé (cache).
// ctx annulé : le téléchargement s'arrête et la partie déjà reçue est effacée (l'élève ne veut plus de cette image).
func (c *Client) Download(ctx context.Context, rel, dest, wantSHA string, prog Progress) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if wantSHA != "" {
		if ok, _ := fileSHAEquals(dest, wantSHA); ok {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	part := dest + ".part"
	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
	}
	canceled := func() error { os.Remove(part); return ErrCanceled }
	for attempt := 0; attempt < 5; attempt++ {
		err := c.fetchRange(ctx, rel, part, &have, prog)
		if ctx.Err() != nil {
			return canceled()
		}
		if err == nil {
			break
		}
		if attempt == 4 {
			return err
		}
		select { // coupure réseau : on reprend là où on s'est arrêté
		case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
		case <-ctx.Done():
			return canceled()
		}
	}
	if wantSHA != "" {
		ok, got := fileSHAEquals(part, wantSHA)
		if !ok {
			os.Remove(part)
			return fmt.Errorf("somme SHA256 incorrecte pour %s (attendu %s, obtenu %s) : téléchargement supprimé, relancez", rel, wantSHA, got)
		}
	}
	return os.Rename(part, dest)
}

func (c *Client) fetchRange(ctx context.Context, rel, part string, have *int64, prog Progress) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", c.url(rel), nil)
	if *have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", *have))
	}
	r, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch r.StatusCode {
	case 200: // le serveur ignore Range : on repart de zéro
		flags |= os.O_TRUNC
		*have = 0
	case 206:
		flags |= os.O_APPEND
	case 416: // déjà complet
		return nil
	default:
		return fmt.Errorf("%s : HTTP %d", rel, r.StatusCode)
	}
	total := *have + r.ContentLength
	if r.ContentLength < 0 {
		total = 0
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	for {
		n, rerr := r.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			*have += int64(n)
			if prog != nil {
				prog(*have, total)
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

func fileSHAEquals(path, want string) (bool, string) {
	f, err := os.Open(path)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, ""
	}
	got := hex.EncodeToString(h.Sum(nil))
	return strings.EqualFold(got, want), got
}
