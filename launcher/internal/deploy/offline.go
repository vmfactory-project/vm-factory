package deploy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"vmfactory/launcher/internal/model"
)

// Mode hors ligne : le catalogue et les scripts des fonctionnalités sont gardés dans le dossier des images
// (cache/_hors-ligne). Copier le dossier « cache » d'un PC sur un autre (bouton « Ouvrir le dossier ») suffit donc
// pour créer des VM sur un PC qui n'a jamais joint le serveur.

const offlineName = "_hors-ligne"

func isOfflineDir(name string) bool { return strings.HasPrefix(name, "_") }

func (e *Env) offlineDir() string { return filepath.Join(e.cacheDir(), offlineName) }

// OfflineCatalogPaths : où chercher une copie du catalogue quand le serveur ne répond pas, dans l'ordre.
func OfflineCatalogPaths(dataDir string) []string {
	ps := []string{LocalCatalogPath(dataDir), filepath.Join(dataDir, "cache", offlineName, "catalog.json")}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		ps = append(ps, filepath.Join(d, "catalog.json"), filepath.Join(d, "cache", offlineName, "catalog.json"))
	}
	return ps
}

func safeRel(rel string) (string, bool) {
	c := filepath.Clean(filepath.FromSlash(rel))
	if rel == "" || filepath.IsAbs(c) || c == ".." || strings.HasPrefix(c, ".."+string(filepath.Separator)) {
		return "", false
	}
	return c, true
}

func writeAtomic(p string, b []byte) {
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if os.WriteFile(p+".tmp", b, 0o644) == nil {
		_ = os.Rename(p+".tmp", p)
	}
}

// fetchFile lit un fichier du serveur (script de fonctionnalité) et en garde une copie ;
// serveur injoignable : la copie est utilisée.
func (e *Env) fetchFile(rel string) ([]byte, error) {
	c, ok := safeRel(rel)
	if !ok {
		return nil, fmt.Errorf("chemin invalide : %s", rel)
	}
	p := filepath.Join(e.offlineDir(), c)
	var err error = fmt.Errorf("aucun serveur")
	if e.Net != nil {
		var b []byte
		if b, err = e.Net.Bytes(rel); err == nil {
			if old, rerr := os.ReadFile(p); rerr != nil || string(old) != string(b) {
				writeAtomic(p, b)
			}
			return b, nil
		}
	}
	if b, lerr := os.ReadFile(p); lerr == nil {
		return b, nil
	}
	return nil, fmt.Errorf("%v (hors ligne : le fichier %s n'est pas sur ce PC ; copiez le dossier des images d'un PC qui a déjà joint le serveur)", err, rel)
}

var prefetchMu sync.Mutex

// prefetchScripts récupère les scripts de toutes les fonctionnalités absents du PC (quelques Ko) :
// un PC qui a joint le serveur une fois peut ensuite tout créer hors ligne.
func (e *Env) prefetchScripts(c model.Catalog) {
	if !prefetchMu.TryLock() {
		return
	}
	defer prefetchMu.Unlock()
	var rels []string
	for _, f := range c.Features {
		for _, rel := range f.Scripts {
			rels = append(rels, rel)
		}
	}
	for _, sc := range c.Scripts { // scripts d'ajout de logiciels : gardés sur le PC (dossier de VM Factory)
		for _, f := range sc.Files {
			rels = append(rels, f.Path)
		}
	}
	for _, rel := range rels {
		{
			cl, ok := safeRel(rel)
			if !ok {
				continue
			}
			if _, err := os.Stat(filepath.Join(e.offlineDir(), cl)); err == nil {
				continue
			}
			_, _ = e.fetchFile(rel)
		}
	}
}
