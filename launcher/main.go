// vmfactory-launcher : télécharge les images de VM depuis votre dossier d'images (servi en HTTP, en local)
// et crée les VM dans VirtualBox ou VMware.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"vmfactory/launcher/internal/deploy"
	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/ui"
)

// Renseigné à la compilation par tools/build-launcher.sh (url de config/vmfactory.toml). Dernier recours : il ne sert
// que sans réglage « Source des images » et sans dossier d'images trouvé à côté du lanceur.
var defaultServer = "http://127.0.0.1:8080"

// Version du lanceur, renseignée à la compilation par tools/build-launcher.sh (-X main.launcherVersion=AAAAMMJJ.HHMM).
// « dev » = compilé à la main : jamais signalé comme dépassé.
var launcherVersion = "dev"

// guiMode : console cachée (Windows, double-clic). Le journal va alors dans launcher.log (dossier de données),
// les erreurs de démarrage dans une boîte de message, et l'utilisateur quitte le lanceur par le bouton « Quitter ».
var guiMode = ""

func dataDir() string {
	for _, k := range []string{"VMFACTORY_DATA"} {
		if d := os.Getenv(k); d != "" {
			return d
		}
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("LOCALAPPDATA"), "VMFactory")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "share", "vmfactory")
}

func openBrowser(u string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		c = exec.Command("open", u)
	default:
		c = exec.Command("xdg-open", u)
	}
	_ = c.Start()
}

// openFolder ouvre un dossier dans l'explorateur de fichiers du système.
func openFolder(dir string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("explorer.exe", dir)
	case "darwin":
		c = exec.Command("open", dir)
	default:
		c = exec.Command("xdg-open", dir)
	}
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }() // explorer.exe renvoie souvent un code non nul : sans importance
	return nil
}

func main() {
	server := flag.String("server", defaultServer, "adresse du dossier d'images (ex. http://127.0.0.1:8080)")
	caFile := flag.String("ca", "", "certificat racine à ajouter (dossier d'images en HTTPS signé par une autorité privée)")
	dry := flag.Bool("dry-run", false, "affiche les commandes hyperviseur sans les exécuter")
	insecure := flag.Bool("insecure", false, "NE PAS VÉRIFIER le certificat (tests uniquement)")
	noBrowser := flag.Bool("no-browser", false, "n'ouvre pas le navigateur")
	apply := flag.String("apply", "", "déploie un laboratoire décrit dans un fichier JSON (sans interface)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage : %s [options] [list | start NOM | stop NOM | destroy NOM]\n\nSans commande : ouvre l'interface web locale.\n\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 && *apply == "" && hideOwnConsole() {
		guiMode = "1"
	}
	if guiMode == "1" { // console cachée : journal dans un fichier
		_ = os.MkdirAll(dataDir(), 0o755)
		if f, err := os.OpenFile(filepath.Join(dataDir(), "launcher.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
			os.Stdout, os.Stderr = f, f
		}
	} else {
		// Double-clic sous Windows (version avec console) : la console se fermerait avant qu'on ait pu lire l'erreur
		pauseOnError = runtime.GOOS == "windows" && flag.NArg() == 0 && *apply == ""
	}
	// Lanceur déjà ouvert (fenêtre du navigateur fermée, puis double-clic) : on rouvre simplement sa page
	if flag.NArg() == 0 && *apply == "" && !*noBrowser {
		if u := runningInstance(); u != "" {
			// Lanceur plus ancien encore ouvert (mise à jour) : on l'arrête et on prend sa place ; sinon on rouvre sa page
			if !replaceOlder(u) {
				openBrowser(u)
				return
			}
		}
	}

	// Source des images (étape 2g), par ordre de priorité :
	//   1. l'option -server (utilisateurs avancés, scripts) : pour cette exécution seulement ;
	//   2. le réglage « Source des images » choisi dans l'interface (fichier source.json du PC) ;
	//   3. un dossier d'images trouvé à côté du lanceur (server/www/launcher/vmfactory-… → server/www) : « Sur ce PC » ;
	//   4. l'adresse embarquée à la compilation (tools/build-launcher.sh), http://127.0.0.1:8080 par défaut.
	forced := false
	flag.Visit(func(f *flag.Flag) { forced = forced || f.Name == "server" || f.Name == "ca" || f.Name == "insecure" })
	sw := &fetch.Switch{}
	settings, saved := fetch.LoadSettings(dataDir())
	srcLabel := ""
	if forced {
		client, err := fetch.New(*server, *caFile, *insecure)
		if err != nil {
			die(err)
		}
		sw.Set(client)
		srcLabel = "Serveur " + strings.TrimPrefix(strings.TrimPrefix(*server, "https://"), "http://")
	} else {
		if !saved {
			if dir := fetch.FindFolder(); dir != "" {
				settings = fetch.Settings{Mode: "dossier", Folder: dir}
			} else {
				settings = fetch.Settings{Mode: "serveur", URL: *server}
			}
		}
		src, label, err := fetch.Build(settings)
		if err != nil {
			fmt.Println("Source des images inutilisable :", err, "— choisissez-la dans l'interface (« Source des images »).")
		} else {
			sw.Set(src)
		}
		srcLabel = label
	}

	var cat model.Catalog
	b, err := sw.Bytes("catalog.json")
	if err == nil {
		err = json.Unmarshal(b, &cat)
	}
	if err != nil {
		// Source injoignable : dernière copie du catalogue. Les VM restent créables avec les images déjà
		// présentes sur le PC (ou copiées depuis un autre PC) : leur SHA256 est vérifié avant usage.
		found := false
		for _, p := range deploy.OfflineCatalogPaths(dataDir()) {
			if b, lerr := os.ReadFile(p); lerr == nil && json.Unmarshal(b, &cat) == nil && len(cat.Templates) > 0 {
				found = true
				break
			}
		}
		switch {
		case found:
			fmt.Printf("Source des images injoignable (%v) : mode hors ligne, avec les images déjà présentes sur ce PC.\n", err)
		case flag.NArg() == 0 && *apply == "":
			// Interface : elle s'ouvre quand même, pour que l'utilisateur choisisse sa source d'images
			fmt.Printf("Aucun catalogue d'images pour l'instant (%v) : choisissez la source dans l'interface.\n", err)
		default:
			die(fmt.Errorf("impossible de lire le catalogue (%s) : %v\n\n"+
				"Choisissez la source des images dans l'interface du lanceur (« Source des images »), ou relancez avec\n"+
				"l'option -server (ex. -server http://192.0.2.10:8080).\n"+
				"Sans réseau : copiez le dossier « cache » d'un PC qui a déjà utilisé VM Factory dans\n  %s\n"+
				"(il contient les images, le catalogue et les scripts), puis relancez", srcLabel, err, dataDir()))
		}
	}

	logf := func(f string, a ...any) { fmt.Printf(f+"\n", a...) }
	var runner hv.Runner = hv.ExecRunner{Log: func(s string) { fmt.Println(s) }}
	if *dry {
		runner = &hv.DryRunner{Log: func(s string) { fmt.Println(s) }}
	}
	vbox, vmw := &hv.VBox{R: runner}, &hv.VMware{R: runner, Pending: filepath.Join(dataDir(), "vmware-inventory-pending.txt")}
	if *dry { // simulation : on fait comme si les deux hyperviseurs étaient installés
		vbox.Bin, vmw.Vmrun, vmw.Vdisk = "VBoxManage", "vmrun", "vmware-vdiskmanager"
	}
	drivers := map[string]hv.Driver{"virtualbox": vbox, "vmware": vmw}
	env := &deploy.Env{
		DataDir: dataDir(), Net: sw, Catalog: cat, Log: logf, Mon: deploy.NewMonitor(),
		Driver: func(n string) (hv.Driver, error) {
			if d, ok := drivers[n]; ok {
				return d, nil
			}
			return nil, fmt.Errorf("hyperviseur inconnu : %s", n)
		},
		Progress: func(what string, d, t int64) {
			if t > 0 {
				fmt.Printf("\r  %s : %d%%   ", what, d*100/t)
			}
		},
	}
	_ = env.ReloadCatalog() // copie locale du catalogue (mode hors ligne) et état « hors ligne » à jour

	switch args := flag.Args(); {
	case *apply != "":
		b, err := os.ReadFile(*apply)
		if err != nil {
			die(err)
		}
		var req model.LabRequest
		if err := json.Unmarshal(b, &req); err != nil {
			die(err)
		}
		if _, err := env.Deploy(req, true); err != nil {
			die(err)
		}
		fmt.Println("\nLaboratoire démarré.")
	case len(args) == 1 && args[0] == "list":
		for _, n := range env.List() {
			fmt.Println(n)
		}
	case len(args) == 2 && args[0] == "start":
		die(env.Start(args[1]))
	case len(args) == 2 && args[0] == "stop":
		die(env.Stop(args[1]))
	case len(args) == 2 && args[0] == "destroy":
		die(env.Destroy(args[1]))
	case len(args) == 0:
		hyp := func() map[string]string {
			out := map[string]string{}
			for n, d := range drivers {
				if _, err := d.Available(); err != nil {
					out[n] = err.Error()
				} else {
					out[n] = ""
				}
			}
			return out
		}
		env.Quiet = true // le lanceur reste ouvert : il ouvre lui-même la fenêtre des VM Windows quand elles ont fini
		srv := ui.New(env, hyp)
		srv.ServerURL = srcLabel
		srv.Source = sw
		srv.SourceForced = forced
		srv.Version = launcherVersion
		srv.OpenFolder = openFolder
		// Nettoyage différé de la bibliothèque VMware : vérifié toutes les 10 s (inutile d'actualiser la page)
		go func() {
			for range time.Tick(10 * time.Second) {
				vmw.Housekeep()
			}
		}()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			die(err)
		}
		if err := srv.StartRelay(ln.Addr().String()); err != nil { // onglet « Proxmox »
			fmt.Println("Onglet Proxmox indisponible :", err)
		}
		u := fmt.Sprintf("http://127.0.0.1:%d/#%s", ln.Addr().(*net.TCPAddr).Port, srv.Token)
		fmt.Println("Interface :", u, "\n(Ctrl+C pour quitter)")
		_ = os.WriteFile(instanceFile(), []byte(u), 0o600)
		srv.Quit = func() {
			_ = os.Remove(instanceFile())
			go func() { time.Sleep(500 * time.Millisecond); os.Exit(0) }()
		}
		if !*noBrowser {
			openBrowser(u)
			// Arrêt automatique quand plus aucune page n'est ouverte (onglet ou navigateur fermé) : 15 s après la
			// fermeture signalée par la page, 3 minutes sans nouvelles sinon. Jamais pendant un travail en cours.
			go func() {
				for range time.Tick(5 * time.Second) {
					if srv.AutoQuitDue(3*time.Minute, 15*time.Second) {
						fmt.Println("Page fermée : arrêt du lanceur")
						srv.Quit()
						return
					}
				}
			}()
		}
		die(http.Serve(ln, srv.Handler()))
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// die quitte si err != nil (et ne fait rien sinon : pratique pour finir un case).
// instanceFile : adresse de l'interface du lanceur en cours d'exécution (un seul lanceur à la fois).
func instanceFile() string { return filepath.Join(dataDir(), "launcher.url") }

// runningInstance renvoie l'adresse de l'interface si un lanceur tourne déjà sur ce PC, sinon "".
func runningInstance() string {
	b, err := os.ReadFile(instanceFile())
	if err != nil {
		return ""
	}
	u := strings.TrimSpace(string(b))
	base, _, _ := strings.Cut(u, "#")
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		return ""
	}
	c := &http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(base)
	if err != nil {
		return ""
	}
	defer r.Body.Close()
	page, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if r.StatusCode != 200 || !strings.Contains(string(page), "VM Factory") {
		return ""
	}
	return u
}

// replaceOlder : si le lanceur déjà ouvert est plus ancien que celui-ci, lui demande de s'arrêter et attend qu'il
// libère la place (true). Un lanceur d'avant le numéro de version n'a pas /api/version : il est considéré plus ancien.
func replaceOlder(u string) bool {
	if launcherVersion == "dev" {
		return false
	}
	base, tok, _ := strings.Cut(u, "#")
	c := &http.Client{Timeout: 3 * time.Second}
	req, _ := http.NewRequest("GET", base+"api/version", nil)
	req.Header.Set("X-Token", tok)
	other := ""
	if r, err := c.Do(req); err == nil {
		var v struct{ Version string }
		if r.StatusCode == 200 {
			_ = json.NewDecoder(r.Body).Decode(&v)
		}
		r.Body.Close()
		other = v.Version
	}
	if other != "" && (other == "dev" || other >= launcherVersion) {
		return false
	}
	req, _ = http.NewRequest("POST", base+"api/quit", strings.NewReader("{}"))
	req.Header.Set("X-Token", tok)
	r, err := c.Do(req)
	if err != nil {
		return false
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		return false // occupé (création en cours) ou trop ancien pour s'arrêter : on rouvre sa page
	}
	for i := 0; i < 20; i++ {
		time.Sleep(500 * time.Millisecond)
		if runningInstance() == "" {
			fmt.Println("Ancien lanceur arrêté : remplacé par celui-ci (version " + launcherVersion + ")")
			return true
		}
	}
	return false
}

var pauseOnError bool

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "Erreur :", err)
		if guiMode == "1" {
			showError("VM Factory", "Erreur : "+err.Error())
		}
		if pauseOnError {
			fmt.Fprint(os.Stderr, "\nAppuyez sur Entrée pour fermer cette fenêtre…")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		os.Exit(1)
	}
}
