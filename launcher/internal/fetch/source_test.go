package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCatalog = `{"schema":1,"templates":[{"id":"debian-cli"},{"id":"pfsense"}]}`

func TestFolderSource(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "catalog.json"), []byte(testCatalog), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "templates", "debian-cli"), 0o755)
	disk := []byte(strings.Repeat("disque", 300000))
	_ = os.WriteFile(filepath.Join(root, "templates", "debian-cli", "disk.vmdk"), disk, 0o644)
	sum := sha256.Sum256(disk)
	sha := hex.EncodeToString(sum[:])
	f := Folder{Root: root}

	if b, err := f.Bytes("catalog.json"); err != nil || string(b) != testCatalog {
		t.Fatalf("catalogue : %v %q", err, b)
	}
	// jamais en dehors du dossier, jamais une adresse
	_ = os.WriteFile(filepath.Join(filepath.Dir(root), "secret.txt"), []byte("x"), 0o644)
	for _, bad := range []string{"../secret.txt", "../../etc/passwd", "http://192.0.2.1/catalog.json"} {
		if b, err := f.Bytes(bad); err == nil {
			t.Errorf("%s lu hors du dossier : %q", bad, b)
		}
	}
	if n, err := CheckFolder(root); err != nil || n != 2 {
		t.Fatalf("CheckFolder : %d %v", n, err)
	}
	if _, err := CheckFolder(t.TempDir()); err == nil {
		t.Fatal("dossier sans catalogue accepté")
	}
	// copie avec progression et vérification SHA256
	dest := filepath.Join(t.TempDir(), "cache", "disk.vmdk")
	var last int64
	if err := f.Download(context.Background(), "templates/debian-cli/disk.vmdk", dest, sha, func(d, tot int64) { last = d }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); len(b) != len(disk) || last != int64(len(disk)) {
		t.Fatalf("copie incomplète : %d octets, progression %d", len(b), last)
	}
	if err := f.Download(context.Background(), "templates/debian-cli/disk.vmdk", dest+"2", strings.Repeat("0", 64), nil); err == nil {
		t.Fatal("somme SHA256 fausse acceptée")
	}
	if _, err := os.Stat(dest + "2.part"); !os.IsNotExist(err) {
		t.Fatal("fichier partiel laissé après une somme fausse")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.Download(ctx, "templates/debian-cli/disk.vmdk", dest+"3", sha, nil); err != ErrCanceled {
		t.Fatalf("annulation : %v", err)
	}
}

func TestPinnedAndProbe(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/catalog.json" {
			_, _ = w.Write([]byte(testCatalog))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()
	fp := Fingerprint(ts.Certificate().Raw)

	p := Probe(ts.URL + "/")
	if p.Error != "" || !p.HTTPS || p.Trusted || p.Fingerprint != fp || p.Templates != 2 {
		t.Fatalf("sonde : %+v", p)
	}
	// bonne empreinte (écrite en minuscules, sans deux-points) : accepté ; mauvaise : refusé
	good, _ := NewPinned(ts.URL, strings.ToLower(strings.ReplaceAll(fp, ":", "")))
	if _, err := good.Bytes("catalog.json"); err != nil {
		t.Fatalf("empreinte validée refusée : %v", err)
	}
	bad, _ := NewPinned(ts.URL, strings.Repeat("AB:", 31)+"AB")
	if _, err := bad.Bytes("catalog.json"); err == nil || !strings.Contains(err.Error(), "empreinte") {
		t.Fatalf("mauvaise empreinte acceptée : %v", err)
	}
	// sans empreinte : certificat privé refusé (vérification normale)
	plain, _ := NewPinned(ts.URL, "")
	if _, err := plain.Bytes("catalog.json"); err == nil {
		t.Fatal("certificat inconnu accepté sans empreinte")
	}
	// HTTP simple
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(testCatalog)) }))
	defer hs.Close()
	if p := Probe(hs.URL); p.Error != "" || p.HTTPS || p.Templates != 2 {
		t.Fatalf("sonde HTTP : %+v", p)
	}
	for _, u := range []string{"192.0.2.10:8080", "ftp://192.0.2.10", "https://"} {
		if p := Probe(u); p.Error == "" {
			t.Errorf("adresse invalide acceptée : %s", u)
		}
	}
}

func TestSettingsAndSwitch(t *testing.T) {
	dir := t.TempDir()
	if _, ok := LoadSettings(dir); ok {
		t.Fatal("réglages trouvés dans un dossier vide")
	}
	www := t.TempDir()
	_ = os.WriteFile(filepath.Join(www, "catalog.json"), []byte(testCatalog), 0o644)
	s := Settings{Mode: "dossier", Folder: www, Proxmox: "https://192.0.2.50"}
	if err := SaveSettings(dir, s); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(SettingsFile(dir)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("fichier des réglages : %v %v", st, err)
	}
	got, ok := LoadSettings(dir)
	if !ok || got != s {
		t.Fatalf("relecture : %+v %v", got, ok)
	}
	src, desc, err := Build(got)
	if err != nil || !strings.HasPrefix(desc, "Dossier ") {
		t.Fatalf("Build : %v %q", err, desc)
	}
	var sw Switch
	if _, err := sw.Bytes("catalog.json"); err == nil {
		t.Fatal("source vide acceptée")
	}
	sw.Set(src)
	if b, err := sw.Bytes("catalog.json"); err != nil || string(b) != testCatalog {
		t.Fatalf("Switch : %v", err)
	}
	if _, _, err := Build(Settings{Mode: "dossier", Folder: filepath.Join(www, "absent")}); err == nil {
		t.Fatal("dossier absent accepté")
	}
	if _, _, err := Build(Settings{Mode: "serveur", URL: "192.0.2.10"}); err == nil {
		t.Fatal("adresse sans http:// acceptée")
	}
	if _, err := CheckURL("https://user:pw@192.0.2.50"); err == nil {
		t.Fatal("adresse avec identifiants acceptée")
	}
}
