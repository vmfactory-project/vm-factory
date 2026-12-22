// vmf-serveur : le serveur VM Factory (édition perso), qui affiche la page Proxmox dans un navigateur.
//
// Étape 2a : on le lance sur son PC pour les essais. Étape 2f : il tournera en service dans un
// conteneur sur un Proxmox. Installation dans un conteneur : tools/proxmox/paquet-conteneur.sh
//
//	vmf-serveur                                  données dans ./donnees-serveur, écoute https://127.0.0.1:8443
//	vmf-serveur -donnees /chemin -ecoute 127.0.0.1:9443
//
// Les serveurs Proxmox se déclarent dans <données>/serveurs/<id>.toml (format de config/proxmox.example.toml).
//
// Réalisé par Julien CHATILLON et François FERMENT.
package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vmfactory/launcher/internal/serveur"
)

const version = serveur.PageVersion // version : launcher/internal/serveur/integre.go (PageVersion)

func main() {
	data := flag.String("donnees", "donnees-serveur", "dossier des données : comptes, certificat, serveurs Proxmox")
	listen := flag.String("ecoute", "127.0.0.1:8443", "adresse et port d'écoute (127.0.0.1 = ce PC seulement) ; plusieurs, séparés par des virgules : la première est obligatoire, les suivantes facultatives (ex. :8443,192.0.2.50:443)")
	names := flag.String("noms", "", "noms ou adresses supplémentaires du certificat, séparés par des virgules")
	project := flag.String("projet", "..", "dossier du projet (tools/, agents/) : sert à fabriquer le CD d'outils des modèles")
	login := flag.String("connexion", "auto", "auto : connexion demandée seulement si le serveur est joignable depuis le réseau ; oui : toujours")
	flag.Parse()
	var addrs []string
	for _, a := range strings.Split(*listen, ",") {
		if a = strings.TrimSpace(a); a != "" {
			addrs = append(addrs, a)
		}
	}
	if len(addrs) == 0 {
		log.Fatal("-ecoute : aucune adresse")
	}
	local := true // connexion facultative seulement si TOUTES les adresses sont limitées à ce PC
	for _, a := range addrs {
		local = local && serveur.IsLoopbackListen(a)
	}
	if *login != "auto" && *login != "oui" {
		log.Fatalf("-connexion : « auto » ou « oui » attendu (la connexion ne peut pas être désactivée sur le réseau)")
	}
	noLogin := *login == "auto" && local

	if err := serveur.EnsureDataDir(*data); err != nil {
		log.Fatalf("dossier des données : %v", err)
	}
	accounts, err := serveur.OpenAccounts(*data)
	if err != nil {
		log.Fatal(err)
	}
	var hosts []string
	for _, h := range strings.Split(*names, ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	for _, a := range addrs {
		if host, _, err := net.SplitHostPort(a); err == nil && host != "" && host != "0.0.0.0" && host != "::" {
			hosts = append(hosts, host)
		}
	}
	cert, fp, err := serveur.LoadOrCreateCert(*data, hosts)
	if err != nil {
		log.Fatal(err)
	}
	servers, errs := serveur.LoadServers(*data)
	for _, e := range errs {
		log.Printf("ATTENTION : serveur Proxmox ignoré : %v", e)
	}

	// Joignable depuis le réseau et aucun compte : code exigé pour créer le premier compte
	setupCode := ""
	if !noLogin && accounts.Empty() {
		if setupCode, err = serveur.SetupCode(*data); err != nil {
			log.Fatalf("code de première connexion : %v", err)
		}
	}
	s := &serveur.Server{SetupCode: setupCode, Accounts: accounts, Sessions: serveur.NewSessions(serveur.SessionIdle, serveur.SessionMax), Servers: servers, Jobs: serveur.NewJobs(), Version: version, DataDir: *data, NoLogin: noLogin, ProjectDir: *project}
	s.StartAuditLoop(serveur.AuditEvery) // audit des serveurs équipés d'un jeton d'audit, toutes les 30 minutes
	handler := s.Handler()               // un seul gestionnaire pour toutes les adresses
	newServer := func(addr string) *http.Server {
		return &http.Server{
			Addr:              addr,
			Handler:           handler,
			TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
			ReadHeaderTimeout: 10 * time.Second,
		}
	}

	fmt.Printf("VM Factory — serveur (édition perso), version %s\n", version)
	fmt.Printf("Données : %s\n", *data)
	fmt.Printf("Serveurs Proxmox déclarés : %d\n", len(servers))
	for _, p := range servers {
		fmt.Printf("  - %s (%s)\n", p.Client.Config().Name, p.ID)
	}
	if len(servers) == 0 {
		fmt.Println("  aucun : ajoutez-en un depuis la page (« Ajouter un serveur »)")
	}
	fmt.Printf("Empreinte du certificat : %s\n", fp)
	for _, a := range addrs {
		if host, port, err := net.SplitHostPort(a); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
			fmt.Printf("Ouvrez : https://<adresse de cette machine>:%s/\n", port)
		} else if host, port, err := net.SplitHostPort(a); err == nil && port == "443" {
			fmt.Printf("Ouvrez : https://%s/\n", host)
		} else {
			fmt.Printf("Ouvrez : https://%s/\n", a)
		}
	}
	switch {
	case noLogin:
		fmt.Println("Connexion désactivée : ce serveur n'écoute que ce PC (127.0.0.1). Sur le réseau, elle sera obligatoire.")
	case accounts.Empty():
		fmt.Println("Aucun compte encore : la page vous demandera de créer le vôtre.")
		fmt.Printf("Code de première connexion : %s (aussi dans %s)\n", setupCode, filepath.Join(*data, serveur.SetupCodeFile))
	}
	// Adresses suivantes (ex. port 443 de l'adresse du conteneur) : facultatives. Au démarrage de la machine, l'adresse
	// peut ne pas être encore en place : on réessaie toutes les 5 secondes, sans bloquer les autres adresses.
	for _, a := range addrs[1:] {
		go func(a string) {
			warned := false
			for {
				err := newServer(a).ListenAndServeTLS("", "")
				if !warned {
					log.Printf("ATTENTION : écoute impossible sur %s pour l'instant (%v) ; nouvel essai toutes les 5 secondes. Le serveur reste joignable sur %s", a, err, addrs[0])
					warned = true
				}
				time.Sleep(5 * time.Second)
			}
		}(a)
	}
	if err := newServer(addrs[0]).ListenAndServeTLS("", ""); err != nil {
		fmt.Fprintln(os.Stderr, "ÉCHEC :", err)
		os.Exit(1)
	}
}
