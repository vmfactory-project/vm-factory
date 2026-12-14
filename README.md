# VM Factory

Réalisé par [Julien CHATILLON](https://julien-chatillon.com) et [François FERMENT](https://francois-ferment.fr) (voir [`AUTEURS.md`](AUTEURS.md)).

**VM Factory** fabrique des **machines virtuelles prêtes à l'emploi** (Windows Server 2025, Windows 11, pfSense,
Debian en ligne de commande, Debian avec bureau, AlmaLinux), les publie sur **votre propre serveur en HTTPS**, et permet
à n'importe qui de monter **un laboratoire complet sur son PC** (VirtualBox *ou* VMware) en quelques clics : réseau
derrière pfSense, adresses IP statiques, DHCP / DNS / Active Directory déjà installés si on le souhaite.

**Pour qui ?**

* **Formateurs et écoles** : distribuer à tout un groupe des environnements de TP identiques, sans installation manuelle.
* **Équipes techniques** : monter rapidement un environnement de test ou de démonstration reproductible.
* **Autodidactes et passionnés de homelab** : s'entraîner sur Active Directory, pfSense, Linux ou la supervision sans
  passer des heures à installer les machines.

> **Prendre en main le projet :** lire d'abord [`docs/MAINTENANCE.md`](docs/MAINTENANCE.md) (mettre à jour le serveur,
> vérifier une modification), puis [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) (fonctionnement).

## Fonctionnement

```
  CÔTÉ ADMINISTRATEUR (serveur VM Factory)
 ┌─────────────────────────────────────────────────┐
 │ ISO ──► vmfactory build ──► disk.qcow2          │
 │         (Packer + QEMU/KVM, installation        │
 │          100 % automatique)                     │
 │                  │                              │
 │ vmfactory publish ──► disk.vmdk + catalogue     │
 │         (1 seul fichier par VM, lisible par     │
 │          VirtualBox ET VMware)                  │
 │ Apache (HTTPS, votre certificat)                │
 └────────────────────────┬────────────────────────┘
                          │ HTTPS
                          ▼
  CÔTÉ UTILISATEUR (sur son PC)
 ┌─────────────────────────────────────────────────┐
 │ 1. télécharge le lanceur (vmfactory.exe)        │
 │ 2. choisit : hyperviseur, VM, réseau,           │
 │    fonctionnalités                              │
 │ 3. le lanceur télécharge UNE fois chaque image, │
 │    crée les VM et leur donne leur configuration │
 │ 4. les VM se configurent seules                 │
 └─────────────────────────────────────────────────┘
```

## Démarrage rapide (installation d'un serveur neuf)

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
