// vmf-faux-proxmox : un FAUX serveur Proxmox, pour essayer la page du serveur VM Factory sans Proxmox
// (Proxmox éteint, pas de réseau, démonstration). Il imite l'API de Proxmox avec des valeurs inventées :
// on peut y « créer », démarrer, arrêter et supprimer des VM, mais tout reste en mémoire, rien n'existe vraiment.
// Il n'a pas d'interface web : ouvert dans un navigateur, il répond « 401 » (jeton absent), comme l'API d'un vrai Proxmox.
//
//	vmf-faux-proxmox                 écoute https://127.0.0.1:18006 et déclare « demo » dans ./donnees-serveur
//	vmf-faux-proxmox -donnees /chemin
//
// Usage : go run ./cmd/vmf-faux-proxmox dans un terminal, puis go run ./cmd/vmf-serveur dans un autre.
//
// Réalisé par Julien CHATILLON et François FERMENT.
package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"vmfactory/launcher/internal/fauxpve"
	"vmfactory/launcher/internal/pve"
	"vmfactory/launcher/internal/serveur"
)

// Jeton inventé : le faux Proxmox n'accepte que celui-ci (comme un vrai, il refuse les autres).
const (
	fakeToken  = "vmfactory@pve!demo"
	fakeSecret = "00000000-0000-0000-0000-000000000000"
)

func main() {
	data := flag.String("donnees", "donnees-serveur", "dossier des données du serveur VM Factory")
	listen := flag.String("ecoute", "127.0.0.1:18006", "adresse et port du faux Proxmox")
	declare := flag.Bool("declarer", true, "déclarer ce faux Proxmox dans le dossier des données (false : à ajouter depuis la page)")
	cluster := flag.String("cluster", "", "simuler un cluster de ce nom, avec un deuxième nœud « pve2 » (vide : Proxmox seul)")
	level := flag.String("niveau", "", "droits de départ du jeton (vide : « vmfactory » ; « perso » : compte personnel sur un Proxmox qu'on n'administre pas)")
	flag.Parse()

	fake := fauxpve.New(fakeToken, fakeSecret)
	if *level != "" {
		fake.SetLevel(*level)
	}
	// Modèle rangé dans un autre pool : visible dans « Autres pools de modèles » (bloc Modèles de la page)
	fake.AddGuest(fauxpve.VM{VMID: 9003, Name: "vmf-debian-bureau", Pool: "vmfactory", Template: 1, Status: "stopped"})
	fake.AddGuest(fauxpve.VM{VMID: 9004, Name: "vmf-alma", Pool: "vmfactory", Template: 1, Status: "stopped"})
	fake.AddGuest(fauxpve.VM{VMID: 105, Name: "fichiers", Pool: "stockage", Status: "running", NoAgent: true, Uptime: 9000})
	fake.AddGuest(fauxpve.VM{VMID: 9500, Name: "vmf-debian13", Pool: "modeles-partages", Template: 1, Status: "stopped"})
	fake.Grant("/pool/modeles-partages", "PersoVM")
	if *cluster != "" {
		fake.Cluster, fake.ExtraNodes = *cluster, []string{"pve2"}
	}
	srv := httptest.NewUnstartedServer(fake)
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("impossible d'écouter sur %s : %v", *listen, err)
	}
	srv.Listener.Close()
	srv.Listener = l
	srv.Config.ErrorLog = log.New(os.Stderr, "", 0)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()

	fp := pve.Fingerprint(srv.Certificate().Raw)
	fmt.Println("Faux Proxmox (démonstration) démarré :", srv.URL)
	if !*declare {
		fmt.Println("Pour l'ajouter depuis la page (« Ajouter un serveur ») :")
		fmt.Println("  Adresse      :", srv.URL)
		fmt.Println("  Empreinte    :", fp, "(à comparer avec celle affichée par la page)")
		fmt.Println("  Méthode manuelle : jeton", fakeToken, "secret", fakeSecret)
	} else {
		if err := serveur.EnsureDataDir(*data); err != nil {
			log.Fatal(err)
		}
		conf := strings.Join([]string{
			"# Créé par vmf-faux-proxmox : serveur de DÉMONSTRATION (valeurs inventées). Supprimez ce fichier après l'essai.",
			`nom = "Démo (faux Proxmox)"`,
			`vm_storage = "local-lvm"`,
			`url = "` + srv.URL + `"`,
			`node = "pve"`, `pool = "vmfactory"`, `iso_storage = "local"`,
			`token_id = "` + fakeToken + `"`, `token_secret = "` + fakeSecret + `"`,
			`fingerprint = "` + fp + `"`,
			`wan_bridge = "vmbr0"`, `vmid_min = 8000`, `vmid_max = 8999`,
			"",
		}, "\n")
		file := filepath.Join(*data, "serveurs", "demo.toml")
		if err := os.WriteFile(file, []byte(conf), 0o600); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Serveur déclaré pour VM Factory :", file)
	}
	fmt.Println("Compte administrateur (méthode automatique, bouton « Droits ») :", "root@pam / "+fauxpve.RootPassword)
	if *level == "" {
		fmt.Println("Droits de départ du jeton : niveau « VM de VM Factory ».")
	} else {
		fmt.Printf("Droits de départ du jeton : niveau « %s ».\n", *level)
	}
	fmt.Println("Les VM « créées » n'existent qu'en mémoire : elles disparaissent quand on arrête ce programme.")
	fmt.Println("Laissez cette fenêtre ouverte, puis lancez vmf-serveur dans une autre (Ctrl+C ici pour arrêter).")
	select {}
}
