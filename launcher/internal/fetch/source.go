package fetch

// Sources des images du lanceur (étape 2g) :
//   - Folder : le dossier d'images sur ce PC (server/www après « tools/vmfactory publish »), lu directement, sans
//     aucun serveur ;
//   - Client : un serveur existant en HTTP ou HTTPS ; en HTTPS avec un certificat privé, l'empreinte du certificat
//     validée une fois par l'utilisateur est retenue (NewPinned), comme pour les serveurs Proxmox ;
//   - Switch : la source en cours, que l'on peut changer sans redémarrer le lanceur.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Source : ce que le lanceur demande à sa source d'images.
type Source interface {
	Bytes(rel string) ([]byte, error)
	Download(ctx context.Context, rel, dest, wantSHA string, prog Progress) error
}

// ---------------------------------------------------------------- dossier sur ce PC

// Folder lit le dossier d'images directement (catalog.json, templates/, features/, scripts/…).
type Folder struct{ Root string }

// path : chemin dans le dossier ; jamais en dehors (« ../ » refusé), jamais une adresse.
func (f Folder) path(rel string) (string, error) {
	if strings.Contains(rel, "://") {
		return "", fmt.Errorf("%s : adresse inattendue pour un dossier d'images", rel)
	}
	clean := filepath.Clean("/" + filepath.FromSlash(rel))
	return filepath.Join(f.Root, clean), nil
}

func (f Folder) Bytes(rel string) ([]byte, error) {
	p, err := f.path(rel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(p)
	if err != nil {
		return nil, fmt.Errorf("%s introuvable dans %s", rel, f.Root)
	}
	if st.Size() > 64<<20 {
		return nil, fmt.Errorf("%s : fichier trop gros", rel)
	}
	return os.ReadFile(p)
}

// Download copie l'image du dossier vers le cache du lanceur (même vérification SHA256 qu'en téléchargement).
func (f Folder) Download(ctx context.Context, rel, dest, wantSHA string, prog Progress) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if wantSHA != "" {
		if ok, _ := fileSHAEquals(dest, wantSHA); ok {
			return nil
		}
	}
	src, err := f.path(rel)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("%s introuvable dans %s", rel, f.Root)
	}
	defer in.Close()
	st, _ := in.Stat()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	part := dest + ".part"
	out, err := os.Create(part)
	if err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	var done int64
	for {
		if ctx.Err() != nil {
			out.Close()
			os.Remove(part)
			return ErrCanceled
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				os.Remove(part)
				return werr
			}
			done += int64(n)
			if prog != nil && st != nil {
				prog(done, st.Size())
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			os.Remove(part)
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if wantSHA != "" {
		if ok, got := fileSHAEquals(part, wantSHA); !ok {
			os.Remove(part)
			return fmt.Errorf("somme SHA256 incorrecte pour %s (attendu %s, obtenu %s) : republiez l'image", rel, wantSHA, got)
		}
	}
	return os.Rename(part, dest)
}

// ---------------------------------------------------------------- serveur à empreinte retenue

// Fingerprint : empreinte SHA-256 d'un certificat, en « AA:BB:… » (comme Proxmox et le serveur VM Factory).
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func normFP(s string) string {
	return strings.ToUpper(strings.NewReplacer(":", "", " ", "").Replace(strings.TrimSpace(s)))
}

// PinnedTLS : configuration TLS qui n'accepte QUE le certificat dont l'empreinte est pin (certificat privé validé
// par l'utilisateur). what : ce qu'il faut revalider en cas de changement (message d'erreur).
func PinnedTLS(pin, what string) *tls.Config {
	want := normFP(pin)
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // remplacé par la comparaison d'empreinte ci-dessous
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || normFP(Fingerprint(raw[0])) != want {
				return errors.New("le certificat du serveur a changé (empreinte différente de celle validée) : vérifiez-le, puis validez la nouvelle empreinte dans " + what)
			}
			return nil
		},
	}
}

// NewPinned : client HTTPS qui n'accepte QUE le certificat dont l'empreinte est pin (certificat privé validé par
// l'utilisateur). pin vide : vérification normale (certificats du système).
func NewPinned(base, pin string) (*Client, error) {
	c, err := New(base, "", false)
	if err != nil || pin == "" {
		return c, err
	}
	c.HTTP.Transport.(*http.Transport).TLSClientConfig = PinnedTLS(pin, "« Source des images »")
	return c, nil
}

// readCert lit le certificat d'un serveur HTTPS sans s'y fier : empreinte, et reconnu ou non par le système.
func readCert(u *url.URL) (fp string, trusted bool, err error) {
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", host,
		&tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}) // on lit le certificat, on ne s'y fie pas encore
	if err != nil {
		return "", false, errors.New("serveur injoignable : " + err.Error())
	}
	cs := conn.ConnectionState()
	conn.Close()
	if len(cs.PeerCertificates) == 0 {
		return "", false, errors.New("aucun certificat présenté")
	}
	leaf := cs.PeerCertificates[0]
	inter := x509.NewCertPool()
	for _, c := range cs.PeerCertificates[1:] {
		inter.AddCert(c)
	}
	_, verr := leaf.Verify(x509.VerifyOptions{DNSName: u.Hostname(), Intermediates: inter})
	return Fingerprint(leaf.Raw), verr == nil, nil
}

// ProbeProxmox interroge une page VM Factory sur Proxmox (vmf-serveur) sans lui faire confiance d'avance : certificat
// présenté, reconnu ou non, et réponse de sa page d'état. Rien n'est enregistré.
func ProbeProxmox(base string) ProbeResult {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	r := ProbeResult{URL: base}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		r.Error = "adresse invalide : elle doit commencer par https:// (ex. https://192.0.2.50)"
		return r
	}
	r.HTTPS = true
	if r.Fingerprint, r.Trusted, err = readCert(u); err != nil {
		r.Error = err.Error()
		return r
	}
	tr := &http.Transport{TLSClientConfig: PinnedTLS(r.Fingerprint, "l'onglet Proxmox")}
	if r.Trusted {
		tr = &http.Transport{}
	}
	req, _ := http.NewRequest(http.MethodGet, base+"/api/etat", nil)
	req.Header.Set("X-VMF", "1")
	resp, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		r.Error = "serveur injoignable : " + err.Error()
		return r
	}
	defer resp.Body.Close()
	var st map[string]json.RawMessage
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&st) != nil {
		r.Error = "cette adresse ne répond pas comme une page VM Factory sur Proxmox"
		return r
	}
	return r
}

// ProbeResult : ce que l'on montre à l'utilisateur avant d'adopter un serveur.
type ProbeResult struct {
	URL         string `json:"url"`
	HTTPS       bool   `json:"https"`
	Fingerprint string `json:"empreinte,omitempty"` // certificat présenté par le serveur (HTTPS)
	Trusted     bool   `json:"reconnu"`             // certificat reconnu par le système (aucune empreinte à retenir)
	Templates   int    `json:"modeles"`
	Error       string `json:"erreur,omitempty"`
}

// Probe interroge un serveur sans lui faire confiance d'avance : certificat présenté, reconnu ou non, et nombre de
// modèles de son catalogue. Rien n'est enregistré.
func Probe(base string) ProbeResult {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	r := ProbeResult{URL: base}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		r.Error = "adresse invalide : elle doit commencer par http:// ou https:// (ex. http://192.0.2.10:8080)"
		return r
	}
	pin := ""
	if u.Scheme == "https" {
		r.HTTPS = true
		if r.Fingerprint, r.Trusted, err = readCert(u); err != nil {
			r.Error = err.Error()
			return r
		}
		if !r.Trusted {
			pin = r.Fingerprint
		}
	}
	c, err := NewPinned(base, pin)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	b, err := c.Bytes("catalog.json")
	if err != nil {
		r.Error = "catalogue illisible : " + err.Error()
		return r
	}
	var cat struct {
		Templates []json.RawMessage `json:"templates"`
	}
	if err := json.Unmarshal(b, &cat); err != nil {
		r.Error = "catalog.json n'est pas un catalogue VM Factory"
		return r
	}
	r.Templates = len(cat.Templates)
	return r
}

// ---------------------------------------------------------------- source changeable

// Switch : la source en cours (dossier ou serveur), remplaçable à chaud depuis l'interface.
type Switch struct {
	mu  sync.RWMutex
	src Source
}

func (s *Switch) Set(src Source) { s.mu.Lock(); s.src = src; s.mu.Unlock() }
func (s *Switch) get() Source    { s.mu.RLock(); defer s.mu.RUnlock(); return s.src }

func (s *Switch) Bytes(rel string) ([]byte, error) {
	src := s.get()
	if src == nil {
		return nil, errors.New("aucune source d'images choisie")
	}
	return src.Bytes(rel)
}

func (s *Switch) Download(ctx context.Context, rel, dest, wantSHA string, prog Progress) error {
	src := s.get()
	if src == nil {
		return errors.New("aucune source d'images choisie")
	}
	return src.Download(ctx, rel, dest, wantSHA, prog)
}
