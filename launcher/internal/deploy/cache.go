package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"vmfactory/launcher/internal/hostinfo"
	"vmfactory/launcher/internal/plan"
)

// Cache des images téléchargées (DataDir/cache/<modèle>/<version>/disk.vmdk).
// Chaque VM est une COPIE complète de l'image : supprimer une image du cache n'abîme aucune VM,
// au pire elle est retéléchargée à la prochaine création.

var errBusy = errors.New("une création de VM est en cours : réessayez quand elle sera terminée")

var (
	cacheMu    sync.Mutex
	cacheFreed int64 // octets libérés depuis le démarrage du lanceur (affiché à l'utilisateur)
)

// CacheInfo : ce que l'utilisateur voit dans l'interface.
type CacheInfo struct {
	SizeBytes  int64        `json:"size_bytes"`  // place occupée par les images en cache
	FreedBytes int64        `json:"freed_bytes"` // place libérée automatiquement depuis le démarrage
	Dir        string       `json:"dir"`         // dossier des images (à ouvrir pour les partager)
	Images     []CacheImage `json:"images"`
}

// CacheImage : une image présente sur le PC (dossier <modèle>/<version>/disk.vmdk).
type CacheImage struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	SizeBytes int64  `json:"size_bytes"`
	Current   bool   `json:"current"`  // version publiée par le serveur
	Complete  bool   `json:"complete"` // disk.vmdk présent (pas seulement un téléchargement interrompu)
}

func (e *Env) cacheDir() string { return filepath.Join(e.DataDir, "cache") }

func dirSize(p string) int64 {
	var n int64
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if i, err := d.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return n
}

// PruneCache supprime du cache toute image qui n'est plus la version publiée par le serveur
// (ancienne version, ou modèle retiré du catalogue). À n'appeler qu'en l'absence de création en cours.
// Renvoie les dossiers supprimés.
func (e *Env) PruneCache() []string {
	if !addMu.TryLock() { // une création de VM utilise peut-être le cache : on reviendra plus tard
		return nil
	}
	defer addMu.Unlock()
	cat := e.CurrentCatalog()
	if len(cat.Templates) == 0 {
		return nil // catalogue vide ou illisible : ne rien conclure
	}
	// Une ancienne version n'est supprimée qu'une fois la nouvelle présente sur le PC : un utilisateur qui reporte la mise à
	// jour (réseau saturé) peut continuer de créer des VM avec la version qu'il a.
	keep := map[string]bool{}
	published := map[string]bool{}
	for _, t := range cat.Templates {
		published[t.ID] = true
		keep[filepath.Join(t.ID, t.Version)] = true
		if _, err := os.Stat(e.cachePath(t)); err != nil {
			for _, v := range e.cachedVersions(t.ID) {
				keep[filepath.Join(t.ID, v)] = true
			}
		}
	}
	_ = published
	cacheMu.Lock()
	defer cacheMu.Unlock()
	var removed []string
	ids, _ := os.ReadDir(e.cacheDir())
	for _, id := range ids {
		if !id.IsDir() || isOfflineDir(id.Name()) {
			continue
		}
		vers, _ := os.ReadDir(filepath.Join(e.cacheDir(), id.Name()))
		for _, v := range vers {
			if !v.IsDir() || keep[filepath.Join(id.Name(), v.Name())] {
				continue
			}
			p := filepath.Join(e.cacheDir(), id.Name(), v.Name())
			n := dirSize(p)
			if os.RemoveAll(p) == nil {
				cacheFreed += n
				removed = append(removed, id.Name()+"/"+v.Name())
				e.logf("Cache : ancienne image %s/%s supprimée (%d Mo libérés)", id.Name(), v.Name(), n>>20)
			}
		}
		_ = os.Remove(filepath.Join(e.cacheDir(), id.Name())) // dossier du modèle, s'il est vide
	}
	return removed
}

// cachedVersions : versions complètes (disk.vmdk présent) d'un modèle dans le cache, de la plus récente à la plus ancienne.
func (e *Env) cachedVersions(id string) []string {
	ents, _ := os.ReadDir(filepath.Join(e.cacheDir(), id))
	var out []string
	for i := len(ents) - 1; i >= 0; i-- {
		if _, err := os.Stat(filepath.Join(e.cacheDir(), id, ents[i].Name(), "disk.vmdk")); ents[i].IsDir() && err == nil {
			out = append(out, ents[i].Name())
		}
	}
	return out
}

// DeleteImage supprime une image du cache (bouton poubelle). Les VM existantes ne sont pas touchées (copies complètes).
func (e *Env) DeleteImage(id, version string) error {
	if id == "" || version == "" || isOfflineDir(id) || strings.ContainsAny(id+version, `/\`) || strings.Contains(id+version, "..") {
		return fmt.Errorf("image invalide")
	}
	if !addMu.TryLock() {
		return errBusy
	}
	defer addMu.Unlock()
	cacheMu.Lock()
	defer cacheMu.Unlock()
	p := filepath.Join(e.cacheDir(), id, version)
	n := dirSize(p)
	if err := os.RemoveAll(p); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(e.cacheDir(), id))
	cacheFreed += n
	e.logf("Cache : image %s/%s supprimée (%d Mo libérés)", id, version, n>>20)
	return nil
}

// ClearCache vide entièrement le cache (bouton « Vider » de l'interface).
func (e *Env) ClearCache() error {
	if !addMu.TryLock() {
		return errBusy
	}
	defer addMu.Unlock()
	cacheMu.Lock()
	defer cacheMu.Unlock()
	// Les images seulement : le catalogue et les scripts gardés pour le mode hors ligne (quelques Ko) restent.
	var n int64
	ents, _ := os.ReadDir(e.cacheDir())
	for _, en := range ents {
		if isOfflineDir(en.Name()) {
			continue
		}
		p := filepath.Join(e.cacheDir(), en.Name())
		sz := dirSize(p)
		if err := os.RemoveAll(p); err != nil {
			cacheFreed += n
			return err
		}
		n += sz
	}
	cacheFreed += n
	e.logf("Cache vidé (%d Mo libérés)", n>>20)
	return nil
}

// Cache renvoie la place occupée et la place libérée depuis le démarrage.
func (e *Env) Cache() CacheInfo {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	info := CacheInfo{SizeBytes: dirSize(e.cacheDir()), FreedBytes: cacheFreed, Dir: e.cacheDir(), Images: []CacheImage{}}
	names, cur := map[string]string{}, map[string]string{}
	for _, t := range e.CurrentCatalog().Templates {
		names[t.ID], cur[t.ID] = t.Name, t.Version
	}
	ids, _ := os.ReadDir(e.cacheDir())
	for _, id := range ids {
		if isOfflineDir(id.Name()) {
			continue
		}
		vers, _ := os.ReadDir(filepath.Join(e.cacheDir(), id.Name()))
		for _, v := range vers {
			if !id.IsDir() || !v.IsDir() {
				continue
			}
			p := filepath.Join(e.cacheDir(), id.Name(), v.Name())
			_, err := os.Stat(filepath.Join(p, "disk.vmdk"))
			info.Images = append(info.Images, CacheImage{ID: id.Name(), Name: names[id.Name()], Version: v.Name(),
				SizeBytes: dirSize(p), Current: cur[id.Name()] == v.Name(), Complete: err == nil})
		}
	}
	return info
}

// diskFree, availMem : place libre sur le disque des données, mémoire disponible (remplaçables dans les tests).
var (
	diskFree = hostinfo.DiskFree
	availMem = hostinfo.AvailMemoryMB
)

// checkMemory refuse de démarrer des VM qui demandent plus de mémoire que le PC n'en a de disponible :
// sinon VirtualBox les met « en pause » (HostMemoryLow) et VMware ralentit tout le PC.
// Marge de 512 Mo pour le système et l'hyperviseur.
func checkMemory(needMB int64, what string) error {
	avail := availMem()
	if avail <= 0 || needMB+512 <= avail {
		return nil
	}
	tot := hostinfo.Get().MemoryMB
	return fmt.Errorf("mémoire insuffisante : %s %s, il ne reste que %s disponibles sur ce PC (%s en tout). "+
		"Réduisez la mémoire des VM (Ressources), arrêtez d'autres VM ou fermez des applications", what, fmtMB(needMB), fmtMB(avail), fmtMB(tot))
}

func fmtMB(mb int64) string {
	if mb >= 1024 {
		return strings.Replace(fmt.Sprintf("%.1f Go", float64(mb)/1024), ".", ",", 1)
	}
	return fmt.Sprintf("%d Mo", mb)
}

const gb = int64(1) << 30

// checkSpace refuse une création qui remplirait le disque : sinon VirtualBox met la VM « en pause »
// en plein démarrage, sans explication pour l'utilisateur. Estimation : image à télécharger (si absente)
// + copie de chaque disque (environ 2,5 fois l'image compressée, au plus sa taille maximale ; mesuré : 16 Go -> 34 Go)
// + 2 Go de marge.
func (e *Env) checkSpace(vms []*plan.VM) error {
	_ = os.MkdirAll(e.DataDir, 0o755)
	free := diskFree(e.DataDir)
	if free < 0 {
		return nil // inconnu : on ne bloque pas
	}
	need := 2 * gb
	seen := map[string]bool{}
	for _, v := range vms {
		d := v.Tmpl.Disk
		if !seen[v.Tmpl.ID] {
			seen[v.Tmpl.ID] = true
			if st, err := os.Stat(e.cachePath(v.Tmpl)); err != nil || st.Size() != d.SizeBytes {
				need += d.SizeBytes // image à télécharger
			}
		}
		c := d.SizeBytes * 5 / 2
		if d.VirtualSize > 0 && c > d.VirtualSize {
			c = d.VirtualSize
		}
		need += c
	}
	if free < need {
		return fmt.Errorf("espace disque insuffisant : il faut environ %d Go libres, il n'y en a que %d sur le disque de %s. "+
			"Libérez de la place (« Vider » les images, supprimer des VM) ou utilisez un autre PC", (need+gb-1)/gb, free/gb, e.DataDir)
	}
	return nil
}
