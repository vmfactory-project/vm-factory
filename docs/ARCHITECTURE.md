# Comprendre VM Factory

Ce document explique **ce que fait chaque morceau, pourquoi il existe, et pourquoi on a fait ces choix**.
Aucune connaissance préalable de Packer, Go ou PowerShell n'est nécessaire.

---

## 1. Le problème, en une phrase

> Fabriquer **une seule fois** chaque machine virtuelle, puis la faire fonctionner **telle quelle** sur VirtualBox *et* sur VMware,
> avec un réseau, des adresses IP et des services (DHCP, DNS, AD…) **choisis par l'étudiant au moment où il la crée**.

Trois difficultés en découlent :

1. VirtualBox et VMware n'ont **pas le même format de VM** (leur « enveloppe » diffère), ni le même matériel virtuel.
2. Une VM figée ne peut pas contenir *à l'avance* l'IP, le nom, le domaine… propres à chaque étudiant.
3. Windows est capricieux : si le matériel change entre la fabrication et le démarrage, il plante (écran bleu).

## 2. L'idée générale

On sépare **le disque** (identique pour tous) de **l'enveloppe** et de **la configuration** (propres à chaque étudiant) :

| Élément | Qui le fabrique | Quand | Commun aux 2 hyperviseurs ? |
|---|---|---|---|
| **Le disque** (OS installé) | le professeur, avec `vmfactory build` | une fois par version | **oui** : un seul fichier `disk.vmdk` |
| **L'enveloppe** (CPU, RAM, cartes réseau…) | le lanceur de l'étudiant | à la création du labo | non, générée pour VirtualBox *ou* VMware |
| **La configuration** (nom, IP, services) | le lanceur de l'étudiant | à la création du labo | **oui** : un petit « CD de config » |

Le disque est lisible par les deux hyperviseurs (le format VMDK est compris par VirtualBox *et* VMware).
C'est ce qui répond à votre souhait : **un seul template à mettre à jour**, pas deux.

## 3. Les cinq décisions importantes (et les alternatives écartées)

### 3.1 Installer avec QEMU/KVM, pas avec VirtualBox ni VMware
Construire dans VirtualBox *et* VMware obligeait à les avoir tous les deux sur le serveur de build, et ils se disputent
l'accès à la virtualisation matérielle (c'était la cause de vos builds séquentiels et de vos plantages `libaio`).
**QEMU/KVM** est déjà dans Linux/Proxmox, ne dépend de personne, et produit un disque que l'on convertit ensuite (`qemu-img`).

### 3.2 Construire sur le « matériel commun » : disque SATA, carte e1000/e1000e, BIOS
Au démarrage, un OS a besoin des **pilotes du contrôleur de disque** sur lequel il est installé. Si on installe Windows
sur un disque « virtio » (le plus rapide sous QEMU) puis qu'on le démarre sur un disque SATA (VirtualBox), Windows ne trouve plus
son disque : `INACCESSIBLE_BOOT_DEVICE`. Solution : on installe **directement sur du SATA**, que Windows, Linux et FreeBSD
connaissent nativement, et que VirtualBox et VMware savent émuler. Même logique pour la carte réseau (`e1000`, et `e1000e`
pour Windows) et pour le firmware (BIOS partout, plus simple que l'UEFI et ses variables stockées hors du disque).

→ On perd un peu de vitesse disque par rapport aux pilotes paravirtualisés ; on gagne la **fiabilité**.

### 3.3 Un « CD de configuration » plutôt que Vagrant, cloud-init ou les outils invités
Pour donner à chaque VM son nom, son IP et ses services, le lanceur fabrique un **mini-CD (ISO)** nommé `LABCFG` et le
branche dans le lecteur de la VM. Au démarrage, un petit **agent** dans la VM cherche ce CD, lit `lab.json`, et applique.
Avantages : fonctionne **à l'identique sur VirtualBox et VMware**, sans réseau, sans outils invités (qui n'existent pas encore
au premier démarrage), sans service à installer. Nous avons écrit nos propres agents (courts, lisibles) plutôt que d'utiliser
cloud-init / Cloudbase-Init : moins de pièces, plus facile à expliquer en cours et à modifier.

### 3.4 Un lanceur unique, avec une interface web locale
Un seul programme `vmfactory.exe` (Windows) ou `vmfactory` (Linux), **sans installation** et sans dépendance.
Il démarre un mini-serveur **uniquement sur le PC de l'étudiant** (`127.0.0.1`) et ouvre le navigateur : c'est l'interface
graphique. Une page web sur Internet ne peut pas piloter vos VM : l'API exige un jeton secret aléatoire et refuse tout
`Host` autre que `127.0.0.1`/`localhost` (protection contre le « DNS rebinding »).

### 3.5 HTTPS avec le certificat de l'établissement, *embarqué* dans le lanceur
Le serveur (Apache) utilise un certificat délivré par l'autorité de l'établissement (Labo-CA, fichier `config/ca/`).
Ce **certificat racine est incorporé dans le lanceur** à la compilation (`tools/build-launcher.sh`) : l'étudiant n'a rien à
installer dans Windows, et le lanceur ne fait confiance qu'aux certificats signés par l'établissement.
Pour que l'IP du serveur puisse changer : **utilisez un nom** (`vmfactory.labo.internal`) dans la configuration, pas une IP.
(Pendant les premiers tests, le serveur était Caddy dans Docker, avec sa propre autorité : c'est abandonné.)

## 4. Le trajet complet d'une VM

```
PROFESSEUR                                                          ÉTUDIANT
(1) vmfactory build win-11
      Packer lance QEMU avec l'ISO Windows + autounattend.xml
      → Windows s'installe seul, WinRM s'active, on copie l'agent lab-init
      → sysprep « généralise » la machine (nouvel identifiant à chaque clone)
      → disk.qcow2
(2) vmfactory publish win-11
      qemu-img → disk.vmdk (compressé) ; SHA256 ; catalog.json mis à jour
                      ───────── HTTPS ─────────►
                                                         (3) le lanceur lit catalog.json
                                                             l'étudiant compose son labo
                                                         (4) plan : réseaux, IP, cartes réseau, scripts
                                                         (5) téléchargement du disque (reprise + SHA256, une fois)
                                                         (6) CD « LABCFG » + création de la VM
                                                             (VBoxManage / vmrun) + démarrage
                                                         (7) dans la VM, l'agent lit le CD :
                                                             mot de passe, IP, nom → redémarrage
                                                             → fonctionnalités (DHCP, AD…) → redémarrages
```

## 5. Le code, fichier par fichier

### Côté professeur
| Fichier | Rôle simple |
|---|---|
| `tools/vmfactory` | Le « chef d'orchestre ». `build` lit `template.toml`, trouve l'ISO, appelle Packer. `publish` convertit le disque en VMDK, calcule son empreinte SHA256 et reconstruit `catalog.json` (le « menu » du serveur). |
| `templates/<id>/template.toml` | La **fiche d'identité** d'une VM : nom, système, matériel, ISO, mot de passe. C'est tout ce qu'on écrit pour ajouter une VM d'une famille connue. |
| `builders/debian`, `windows`, `pfsense` | La **recette d'installation** d'une famille d'OS : quelles touches taper, quel fichier de réponses, quels scripts lancer à la fin. |
| `templates/debian-*/preseed.cfg` | Les réponses à toutes les questions de l'installeur Debian (langue, partitions, paquets…). |
| `builders/windows/autounattend.xml.tpl` | Idem pour Windows (un seul fichier, adapté Server/Client par les variables). |
| `builders/windows/sysprep-unattend.xml.tpl` | Consignes pour `sysprep` : nouveau nom et nouvel identifiant à chaque clone, pas de questions au premier démarrage. |
| `agents/*` | Les programmes **dans** les VM qui lisent le CD de config (voir §3.3). |
| `features/*` | Les « options » : un dossier par fonctionnalité, avec une version par système (`linux.sh`, `windows.ps1`). |
| `server/` | Configuration Apache (serveur web HTTPS), page d'accueil, et `www/` : le dossier réellement publié. |

### Côté étudiant : le lanceur (dossier `launcher/`, en Go, sans bibliothèque externe)
| Paquet | Rôle simple |
|---|---|
| `internal/model` | Les structures de données partagées (catalogue, demande de labo). |
| `internal/plan` | **Le cerveau.** Vérifie la demande (noms, IP, doublons, pfSense présent ?), attribue les IP statiques, décide des cartes réseau de chaque VM, et écrit `lab.json`/`lab.env` + le `config.xml` de pfSense. |
| `internal/isogen` | Fabrique un fichier ISO9660 en mémoire (le CD de config) : indispensable car Windows n'a pas d'outil pour cela. |
| `internal/fetch` | Téléchargements HTTPS avec **reprise** après coupure, vérification **SHA256** et cache. |
| `internal/hv` | Les « pilotes » VirtualBox (`VBoxManage`) et VMware (`vmrun`, fichier `.vmx`). Mode `--dry-run` : affiche les commandes sans les exécuter. |
| `internal/deploy` | Enchaîne : plan → téléchargements → CD → création → démarrage ; sait aussi démarrer/arrêter/supprimer un labo. |
| `internal/ui` + `web/index.html` | L'interface web locale (et son API protégée). |

## 6. Le réseau d'un laboratoire

```
                Internet (via la carte NAT de l'hyperviseur)
                              │ em0 (WAN, DHCP)
                       ┌──────┴──────┐
                       │   pfSense   │  em1 = lan_server  10.10.10.1/24
                       │ routeur/FW  │  em2 = lan_client  10.10.20.1/24
                       └─┬─────┬───┬─┘  em3 = lan_dmz     10.10.30.1/24
        réseau interne ──┘     │   └── réseau interne
        lan_client             │       lan_dmz
        (Windows 11 …)    lan_server (Windows Server, Debian …)
```
* **VirtualBox** : chaque réseau est un « réseau interne » (`intnet`) portant un nom unique par labo.
* **VMware** : chaque réseau est un « segment LAN » privé (`pvn`), qui ne demande aucun droit administrateur ni configuration de réseaux virtuels.
* Les VM derrière pfSense ont une **IP statique**, pfSense comme passerelle et comme DNS. Les adresses sont attribuées automatiquement (à partir de `.10`) ou choisies par l'étudiant, et **vérifiées** (hors réseau, doublon, adresse de diffusion…).
* Option **« IP dynamique »** (par VM) : pas d'IP statique, l'adresse vient d'un serveur DHCP du même réseau (fonctionnalité « Serveur DHCP » d'une autre VM, ou DHCP de pfSense configuré à la main). L'interface prévient s'il n'y en a aucun.
* Les VM **sans** pfSense utilisent simplement la carte NAT (DHCP, accès Internet).
* Limite voulue : le PC hôte **ne voit pas** les réseaux internes. L'étudiant travaille depuis les VM (par exemple l'interface web de pfSense depuis Windows 11 : `https://10.10.20.1`).

## 7. Pourquoi pfSense redémarre une fois
pfSense lit sa configuration au tout début du démarrage. Notre agent la remplace *après* cette lecture ; il faut donc **un redémarrage**
pour qu'elle s'applique. Au premier lancement d'un labo, pfSense démarre donc deux fois (≈ 1 minute de plus). Ensuite, plus rien.

## 8. Ce qu'il faut retenir
* **Un disque par VM** → mises à jour simples (`build` + `publish`, les étudiants reçoivent la nouvelle version au lancement suivant).
* **Rien de spécifique à un hyperviseur n'est fabriqué à l'avance** : tout ce qui diffère est généré à la volée par le lanceur.
* **Tout est piloté par des fichiers texte** (`template.toml`, `feature.toml`) : ajouter un OS ou une option ne demande pas de programmer (voir [ADD-TEMPLATE.md](ADD-TEMPLATE.md)).
