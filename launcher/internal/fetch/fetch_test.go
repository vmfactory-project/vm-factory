package fetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDownloadResumeAndVerify(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 300000) // 3 Mo
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "disk.vmdk", time.Time{}, bytes.NewReader(data)) // gère Range
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	dir := t.TempDir()
	dest := filepath.Join(dir, "disk.vmdk")

	// simule une coupure : un .part contenant le début du fichier
	os.WriteFile(dest+".part", data[:1000000], 0o644)
	var last int64
	if err := c.Download(context.Background(), "/x/disk.vmdk", dest, want, func(d, _ int64) { last = d }); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, data) {
		t.Fatal("contenu différent après reprise")
	}
	if last != int64(len(data)) {
		t.Fatalf("progression finale %d", last)
	}
	// 2e appel : cache, aucun téléchargement
	if err := c.Download(context.Background(), "/inexistant", dest, want, nil); err != nil {
		t.Fatalf("le cache aurait dû suffire : %v", err)
	}
	// mauvais hash -> erreur et fichier supprimé
	bad := filepath.Join(dir, "bad.vmdk")
	if err := c.Download(context.Background(), "/x/disk.vmdk", bad, "00"+want[2:], nil); err == nil {
		t.Fatal("un hash faux doit échouer")
	}
	if _, err := os.Stat(bad); err == nil {
		t.Fatal("fichier corrompu conservé")
	}
}

// « Annuler le téléchargement » : le transfert s'arrête vite, ErrCanceled est renvoyé et la partie reçue est effacée.
func TestDownloadCancel(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100000000")
		for i := 0; i < 1000; i++ { // envoi lent : 1 Ko toutes les 10 ms
			if _, err := w.Write(make([]byte, 1024)); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(10 * time.Millisecond)
		}
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	dest := filepath.Join(t.TempDir(), "disk.vmdk")
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{}, 1)
	go func() { <-started; cancel() }()
	t0 := time.Now()
	err := c.Download(ctx, "/x/disk.vmdk", dest, "00", func(d, _ int64) {
		select {
		case started <- struct{}{}:
		default:
		}
	})
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("attendu ErrCanceled, obtenu %v", err)
	}
	if time.Since(t0) > 3*time.Second {
		t.Fatalf("annulation trop lente : %v", time.Since(t0))
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatalf("le .part devait être effacé (%v)", err)
	}
}
