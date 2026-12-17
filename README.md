# VM Factory 

Réalisé par [Julien CHATILLON](https://julien-chatillon.com) et [François FERMENT](https://francois-ferment.fr) (voir [`AUTEURS.md`](AUTEURS.md)).

<p align="center"><img src="docs/guide-etudiant/ecran-1.png" alt="Interface du lanceur VM Factory" width="900"></p>

**VM Factory** fabrique des **machines virtuelles prêtes à l'emploi** (Windows Server 2025, Windows 11, pfSense,
Debian en ligne de commande, Debian avec bureau, AlmaLinux) et permet de monter **un laboratoire complet sur son PC**
(VirtualBox *ou* VMware) en quelques clics : réseau derrière pfSense, adresses IP statiques, DHCP / DNS / Active
Directory déjà installés si on le souhaite.

Il s'utilise **seul sur votre PC**, ou avec un **serveur** pour distribuer les mêmes machines à tout un groupe.

**Pour qui ?**

* **Autodidactes et passionnés de homelab** : s'entraîner sur Active Directory, pfSense, Linux ou la supervision sans
  passer des heures à installer les machines.
* **Équipes techniques** : monter rapidement un environnement de test ou de démonstration reproductible.
* **Formateurs et écoles** : distribuer à tout un groupe des environnements de TP identiques, sans installation manuelle.

> **Prendre en main le projet :** lire d'abord [`docs/MAINTENANCE.md`](docs/MAINTENANCE.md) (mettre à jour le serveur,
> vérifier une modification), puis [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) (fonctionnement).

## Faut-il un serveur ?

**Non.** VM Factory a deux parties :

1. **La fabrication des images** (`tools/vmfactory build` puis `publish`) : à faire une fois par modèle, sur une machine
   Linux capable de virtualisation (KVM). Votre propre PC sous Linux, ou une VM Linux, suffit.
2. **Le lanceur** : il crée les VM sur votre PC, dans VirtualBox ou VMware. Il récupère les images auprès d'un simple
   dossier servi en HTTP : un serveur web local d'une ligne (`python3 -m http.server`) fait parfaitement l'affaire.

Le serveur permanent (Apache en HTTPS) ne sert qu'à **distribuer** les images et le lanceur à plusieurs personnes.

| Usage | Ce qu'il vous faut |
|---|---|
| **Personnel** (un seul PC) | Une machine Linux pour fabriquer les images, puis un serveur web local et le lanceur sur votre PC |
| **Partagé** (classe, équipe) | Une machine de fabrication + un serveur Apache en HTTPS pour distribuer à tout le monde |

## Fonctionnement

```
  FABRICATION (une fois, sur une machine Linux)
 ┌─────────────────────────────────────────────────┐
 │ ISO ──► vmfactory build ──► disk.qcow2          │
 │         (Packer + QEMU/KVM, installation        │
 │          100 % automatique)                     │
 │                  │                              │
 │ vmfactory publish ──► disk.vmdk + catalogue     │
 │         (1 seul fichier par VM, lisible par     │
 │          VirtualBox ET VMware)                  │
 └────────────────────────┬────────────────────────┘
                          │ HTTP (local)  ou  HTTPS (serveur partagé)
                          ▼
  UTILISATION (sur le PC)
 ┌─────────────────────────────────────────────────┐
 │ 1. ouvre le lanceur                             │
 │ 2. choisit : hyperviseur, VM, réseau,           │
 │    fonctionnalités                              │
 │ 3. le lanceur télécharge UNE fois chaque image, │
 │    crée les VM et leur donne leur configuration │
 │ 4. les VM se configurent seules                 │
 └─────────────────────────────────────────────────┘
```

Une fois les images téléchargées, le lanceur les garde en cache : il fonctionne ensuite **hors ligne**, même si le
serveur (local ou distant) est arrêté.

## Démarrage rapide : usage personnel (sans serveur)

Sur une machine Linux (Debian 12/13 recommandée) avec la virtualisation activée :

```bash
# 1. Installer les outils et préparer la configuration
sudo ./tools/setup-build-host.sh                   # Packer, QEMU, Go, Python
cp config/vmfactory.example.toml config/vmfactory.toml
#    dans config/vmfactory.toml, mettez : url = "http://127.0.0.1:8080"
./tools/vmfactory check                            # tout est-il prêt ?

# 2. Fabriquer et publier les images (Debian d'abord : c'est le plus simple pour valider la chaîne)
#    Les ISO Windows et pfSense sont à déposer dans isos/ (voir docs/WINDOWS.md et docs/PFSENSE.md)
./tools/vmfactory build debian-cli                 # ~10-15 min
./tools/vmfactory publish debian-cli               # -> server/www/

# 3. Compiler le lanceur (Windows + Linux)
./tools/build-launcher.sh                          # -> server/www/launcher/vmfactory-*
./tools/vmfactory catalog

# 4. Servir les images en local (terminal à laisser ouvert)
cd server/www && python3 -m http.server 8080 --bind 127.0.0.1
```

Dans un second terminal, lancez le lanceur :

```bash
./server/www/launcher/vmfactory-linux-amd64
```

L'interface s'ouvre dans le navigateur et affiche « Serveur 127.0.0.1:8080 · connecté ».

* **Lanceur déjà compilé avec une autre adresse** : ajoutez simplement l'option `-server http://127.0.0.1:8080`.
* **Sous Windows** : même principe, avec `vmfactory-windows-amd64.exe -server http://<adresse>:8080`.
* **Partager avec d'autres PC du réseau local** : remplacez `--bind 127.0.0.1` par `--bind 0.0.0.0`, puis lancez les
  autres lanceurs avec `-server http://<IP-de-votre-PC>:8080`.

## Démarrage rapide : usage partagé (serveur HTTPS)

```bash
# 0. Sur une VM Debian 12/13 avec virtualisation imbriquée activée (CPU « host »)
sudo ./tools/setup-build-host.sh                   # Packer, QEMU, Go, Python
cp config/vmfactory.example.toml config/vmfactory.toml   # puis adaptez l'URL du serveur
./tools/vmfactory check                            # tout est-il prêt ?
./tools/verifier.sh                                # le code du projet est-il cohérent ?

# 1. Déposez les ISO Windows et pfSense dans isos/ (voir docs/WINDOWS.md et docs/PFSENSE.md)
# 2. Fabriquez et publiez (Debian d'abord : c'est le plus simple pour valider la chaîne)
./tools/vmfactory validate debian-cli              # vérifie la syntaxe avant de lancer
./tools/vmfactory build debian-cli                 # ~10-15 min (dans tmux)
./tools/vmfactory publish debian-cli
#    … puis debian-gui, win-server-2025, win-11, pfsense

# 3. Serveur HTTPS (Apache + votre certificat, voir docs/SERVEUR-APACHE.md)
sudo ./tools/setup-apache.sh

# 4. Lanceur (adresse du serveur + certificat embarqués)
./tools/build-launcher.sh                          # -> server/www/launcher/vmfactory-*
./tools/vmfactory catalog
```

Les utilisateurs ouvrent ensuite l'adresse de votre serveur (par exemple `https://vmfactory.labo.internal/`) : une page
d'accueil leur propose le lanceur à télécharger.

Pour **mettre à jour** un serveur déjà installé avec une nouvelle version du projet : `./tools/deploy.sh ~/vmfactory.zip`
(voir [docs/MAINTENANCE.md](docs/MAINTENANCE.md)).

## Images Windows

Les images ne sont pas fournies dans ce dépôt : chacun fabrique les siennes à partir de ses propres ISO. Pour Windows,
c'est aussi une obligation : la licence Microsoft interdit de redistribuer des images Windows. Les ISO d'évaluation
officielles (90 jours pour Windows 11, 180 jours pour Windows Server) suffisent pour démarrer (voir docs/WINDOWS.md).

## Où lire quoi

| Document | Pour |
|---|---|
| [docs/MAINTENANCE.md](docs/MAINTENANCE.md) | **Mettre à jour** le serveur, vérifier une modification, tâches périodiques |
| [docs/AIDE-MEMOIRE.md](docs/AIDE-MEMOIRE.md) | Les commandes du quotidien |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | **Comprendre** comment tout fonctionne et pourquoi (explications simples du code) |
| [docs/SCRIPTS.md](docs/SCRIPTS.md) | Écrire ou modifier un script de la partie 4 « Ajouter des logiciels » |
| [docs/ADD-TEMPLATE.md](docs/ADD-TEMPLATE.md) | **Ajouter un nouvel OS** ou une nouvelle fonctionnalité |
| [docs/SERVEUR-APACHE.md](docs/SERVEUR-APACHE.md) | Le serveur web (Apache, certificat) |
| [docs/WINDOWS.md](docs/WINDOWS.md) | ISO, licences, outils invités, dépannage |
| [docs/PFSENSE.md](docs/PFSENSE.md) | ISO, installation automatique, plan B manuel, fonctionnement |
| [docs/RISKS.md](docs/RISKS.md) | Défis de conception et points fragiles |
| `docs/pdf/` | Guide d'utilisation du lanceur et procédure d'administration du serveur (PDF ; sources dans `docs/guide-etudiant/` et `docs/procedure-enseignant/`) |

## Arborescence

```
tools/vmfactory          outil d'administration (check, validate, build, publish, catalog, prune, new-template, new-script)
tools/verifier.sh        vérifie tout le projet (tests du lanceur, scripts, fichiers .toml) avant une livraison
tools/deploy.sh          applique une nouvelle version (zip) sur le serveur, sans laisser de fichiers périmés
templates/<id>/          UN dossier par type de VM : template.toml (+ fichiers de réponses)
builders/<famille>/      COMMENT installer une famille d'OS (debian, windows, pfsense) : scripts Packer
agents/{linux,windows,freebsd}/   petits programmes à l'intérieur des VM qui appliquent la configuration au 1er démarrage
features/<id>/           fonctionnalités choisies à la création (dhcp-server, dns-server, ad-ds, ad-join, web-server…)
scripts/<id>/            logiciels ajoutés après coup (partie 4 : GLPI, Zabbix, WordPress, Samba, Docker…)
launcher/                le lanceur (Go, sans dépendance) + son interface web locale
server/                  configuration Apache + page d'accueil + dossier publié (www/)
config/  isos/  work/    configuration, ISO fournis par vous, résultats de build
```

## Licence

VM Factory est distribué sous **licence MIT** (voir [`LICENSE`](LICENSE)) : chacun peut l'utiliser, le modifier et le
redistribuer librement, à condition de conserver la mention de copyright. Le logiciel est fourni « en l'état », sans
garantie ni obligation de maintenance de la part des auteurs.
