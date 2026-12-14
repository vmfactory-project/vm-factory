# Modifications de fichiers partagés (branche `windows`)

Règle du projet : un fichier partagé n'est modifié qu'après annonce ici. Chaque entrée dit **quoi**, **pourquoi**,
**comment l'annuler** et **ce qui est vérifié**.

## 2026-11-03 — Suivi de la configuration des VM Windows + fenêtre ouverte à la fin
Demande de Julien : voir l'avancement de l'installation automatique (Active Directory, DHCP, DNS…) et n'ouvrir la
fenêtre d'une VM Windows qu'une fois tout installé, sans intervention humaine.

### Principe
* L'agent Windows (`agents/windows/lab-init.ps1`) écrit une ligne par étape sur le **port série COM1** de la VM :
  `LF|STEP|<étapes finies>|<total>|<texte>` puis `LF|DONE|<total>|<total>|Terminé`.
* Le lanceur branche COM1 sur un **fichier** de l'hôte (`<labo>/status/<VM>.log`) : VirtualBox `--uart1 0x3F8 4 --uartmode1 file …`,
  VMware `serial0.fileType = "file"`. **Aucun outil invité nécessaire**, même mécanisme pour les deux hyperviseurs.
* Le lanceur lit ce fichier, affiche des barres d'avancement dans la page, et — **VirtualBox seulement** — démarre les VM
  Windows en `headless` puis ouvre leur fenêtre (`VirtualBoxVM --startvm <nom>`) au signal `DONE`.
* Sécurités : si aucune ligne n'arrive en 8 min (disque avec l'ancien agent, pas de port série), la fenêtre s'ouvre quand
  même ; délai maximal 90 min. Le mode sans fenêtre n'est activé que par l'interface web (`env.Quiet`), jamais en ligne de commande.
* Les VM Linux/pfSense ne changent pas (fenêtre immédiate).

### Fichiers partagés touchés
| Fichier | Changement |
|---|---|
| `launcher/internal/hv/hv.go` | `Runner.Spawn`, `Driver.Show`, `VMSpec.StatusFile` |
| `launcher/internal/hv/vbox.go` | port série vers fichier (si `StatusFile`), `Show` |
| `launcher/internal/hv/vmware.go` | `serial0.*` dans le .vmx (si `StatusFile`), `Show` sans effet |
| `launcher/internal/deploy/deploy.go` + `monitor.go` (nouveau) | `StatusFile` pour les VM Windows, démarrage silencieux, suivi |
| `launcher/internal/ui/server.go` + `web/index.html` | route `/api/status`, barres d'avancement |
| `launcher/main.go` | `Mon`, `Quiet` pour l'interface web |
| `agents/windows/lab-init.ps1` (côté Windows) | envoi des lignes d'état, fichier enregistré en UTF-8 avec BOM |

### Vérifié / à vérifier
* Vérifié (tests automatiques, `go vet`, `gofmt`, `go test -race`) : lecture du fichier d'état, commandes générées pour VirtualBox
  et VMware, démarrage headless + ouverture de la fenêtre, ouverture de secours, pas d'effet en ligne de commande.
* **À vérifier sur une vraie machine** : que VirtualBox écrit bien COM1 dans le fichier au fil de l'eau, et que
  `VirtualBoxVM --startvm <nom>` ouvre bien la fenêtre d'une VM déjà démarrée en headless. En cas d'échec, la VM reste
  utilisable depuis VirtualBox (« Montrer »), et le journal du lanceur le dit.
* Non fait : VMware (fenêtre ouverte dès le démarrage, seul le suivi d'avancement s'applique).

### Pour annuler
`git revert` du commit « Lanceur : suivi de la configuration Windows… » (un seul commit regroupe tout).

## 2026-11-03 — Intégration dans la v2 du lanceur (côté François)
Le commit « Lanceur : suivi de la configuration Windows… » visait le lanceur v1. Sa partie **agent** est reprise telle quelle
(commit de Julien) ; sa partie **lanceur** est adaptée à la v2 (environnement par hyperviseur, VM ajoutées une à une) :
* `deploy/monitor.go` repris ; ajouts : `forget` (le suivi s'arrête à l'arrêt, au redémarrage ou à la suppression de la VM) et
  **une VM éteinte n'est jamais rallumée** par l'ouverture de sa fenêtre (`VirtualBoxVM --startvm` la démarrerait).
* Démarrage sans fenêtre **seulement à la création** (`AddVMs`) ; « Démarrer » / « Redémarrer » : fenêtre normale, avancement affiché.
* L'avancement est affiché **dans la colonne « État »** de la liste des VM (plus de bloc séparé) ; `/api/status` est conservé.
* Bouton « Fenêtre » / menu « Ouvrir la fenêtre » (VirtualBox, VM Windows allumée), si la fenêtre ne s'est pas ouverte seule.
* `Runner.Spawn` devient facultatif (`hv.spawn`) : les runners de test existants n'ont pas à le fournir.
* `features/ad-join/feature.toml` : compte par défaut `Administrateur` (le défaut du fichier .toml l'emportait sur celui du script).
* Interface : en cochant « Joindre un domaine », l'IP du contrôleur de domaine déjà créé (VM avec `ad-ds`) est proposée.
Annuler : `git revert` du commit « Lanceur v2 : suivi de la configuration Windows… ».

## 2026-11-03 — Fonctionnalités selon le genre de machine (côté François)
Demande : Windows 11 (poste client) ne doit proposer que « Joindre un domaine ».
* `feature.toml` : nouvelle clé facultative `kinds = ["server"]` (ad-ds, dhcp-server, dns-server, web-server).
* Genre d'un modèle : clé `kind` de `template.toml`, sinon `windows_kind` de sa section `[build]` (déjà présente chez Julien :
  `client` pour win-11, `server` pour win-server-2025). **Aucun fichier Windows modifié, aucune image à republier**
  (`./tools/vmfactory catalog` suffit). Modèles sans genre (Debian) : toutes les fonctionnalités, comme avant.

## 2026-11-03 — Ouverture de la fenêtre sous VirtualBox : sauvegarde d'état puis relance (côté François)
Constaté sous Proxmox : `VirtualBoxVM --startvm` sur une VM démarrée en headless échoue (« Échec de l'ouverture de session »),
VirtualBox ne sait pas attacher une fenêtre à une VM headless. `VBox.Show` fait désormais `controlvm … savestate`, attend l'état
« saved », puis `startvm --type gui` : Windows reprend où il en était (10 à 20 s pour 4 Go). Une VM éteinte n'est jamais allumée.

## 2026-11-03 — Outils invités installés à la création (côté François)
Demande : les images Windows restent neutres (un seul .vmdk pour VirtualBox et VMware), les outils de l'hyperviseur sont
installés au premier démarrage.
* Le lanceur attache aux VM Windows un **second CD** : l'ISO des outils fournie par l'hyperviseur installé sur le PC
  (`VBoxGuestAdditions.iso` de VirtualBox, `windows.iso` de VMware Workstation). Rien si l'ISO est absente.
* Nouvelle fonctionnalité `features/guest-tools` (`auto = true` : ajoutée d'office aux VM Windows, en premier, et cachée ;
  `any_network = true` : aussi en NAT/DHCP). Son script installe les outils depuis ce CD puis demande un redémarrage (3010).
  **Aucun changement de l'agent ni des images.** L'étiquette affichée pendant l'installation sera « guest-tools » tant que
  `$FeatureNames` de `lab-init.ps1` ne la connaît pas (à ajouter : `'guest-tools' = 'Outils invités'` au prochain rebuild).
* `features/ad-join/linux.sh` : jonction d'une Debian (poste de travail) au domaine (realmd + SSSD). Le mot de passe par
  défaut est celui du modèle Windows serveur. Debian « poste de travail » devient un modèle `kind = "client"`.

## 2026-11-04 — ad-join : DHCP autorisé, compte localisé, message clair (côté François, retours de Julien)
* `feature.toml` : `any_network = true` (un poste en DHCP peut joindre le domaine) ; libellés clarifiés.
  Le défaut du compte est `Administrateur` depuis le 03/11 (la copie de Julien était antérieure).
* `windows.ps1` : avec le compte par défaut, essaie `Administrateur` puis `Administrator` ; sur une erreur
  d'authentification, message clair « compte introuvable ou mot de passe incorrect pour <domaine>\<compte> ».
  (Les 3 essais restent faits par l'agent : ne pas réessayer sur ce type d'erreur demanderait une retouche de lab-init.ps1.)
* `linux.sh` : en DHCP, `supersede domain-name-servers` dans dhclient.conf pour garder le contrôleur comme DNS.
* Relais DHCP dans pfSense : à faire à partir du bloc `<dhcrelay>` d'une configuration réglée à la main par Julien.

## 2026-11-04 — Compte labo / P@ssw0rd, mode anglais, fin du nom LabFactory (côté François)
* Nouvelle fonctionnalité `features/default-account` (`auto = true`, `any_network = true`, cachée) : sur chaque VM Windows
  créée par le lanceur, crée le compte du lab (`$Lab.login_user`, par défaut **labo**) avec le mot de passe `admin_password`
  (par défaut **P@ssw0rd**) et l'ajoute aux Administrateurs (SID S-1-5-32-544, indépendant de la langue).
  Le compte du modèle (`student` / `Administrateur`) reste présent. **Aucun changement de l'agent ni des images.**
  Pour l'étiquette pendant l'installation : `'default-account' = 'Compte du lab'` dans `$FeatureNames` de `lab-init.ps1` au prochain rebuild.
* `templates/win-*/template.toml` : seules des lignes `name_en` / `description_en` / `notes_en` ont été ajoutées (mode anglais du
  lanceur), et les notes françaises indiquent désormais labo / P@ssw0rd.
* `features/*/feature.toml` : lignes `name_en` / `description_en` / `label_en` ajoutées.
* `agents/windows/install-agent.ps1` : règle de pare-feu renommée « VM Factory ICMPv4 in » (prise en compte au prochain build
  d'image ; les images actuelles gardent « LabFactory ICMPv4 in », sans conséquence).

## 2026-11-05 — Jonction au domaine plus rapide (côté François)
* `features/guest-tools/windows.ps1` : si une fonctionnalité suivante redémarre de toute façon la VM (`ad-join`, `ad-ds`),
  le script termine par `exit 0` au lieu de `exit 3010` : **un redémarrage de moins** (les outils invités deviennent actifs
  au redémarrage de fin de jonction / de promotion).
* `features/ad-join/windows.ps1` :
  * après la réponse DNS (`_ldap._tcp.dc._msdcs`), attend aussi que le contrôleur réponde en LDAP (389) et Kerberos (88), 5 min au plus ;
  * erreurs passagères de `Add-Computer` : nouvel essai **dans le script** toutes les 15 s (20 fois) au lieu d'échouer et
    d'attendre les 60 s de l'agent entre deux essais. Les erreurs d'authentification passent toujours au compte suivant.
* Rien à changer dans l'agent ni les images. Pistes qui demanderaient un rebuild de l'agent (à voir avec Julien) :
  renommer la machine et la joindre au domaine en un seul redémarrage (`Add-Computer -NewName`), au lieu du redémarrage
  de la phase « base » puis de celui de la jonction.

## 2026-11-05 — Serveur DHCP : étendue d'un autre réseau, options, autorisation AD (retour de Julien, côté François)
Cause du bug : l'étendue était créée d'après la plage demandée (10.10.20.50-150, réseau lan_client), mais
`Set-DhcpServerv4OptionValue` utilisait l'identifiant du réseau du serveur (10.10.10.0) → erreur, et avec
`$ErrorActionPreference = 'Stop'` la dernière ligne (`Add-DhcpServerInDC`, dans un try/catch vide) n'était jamais atteinte.
* `features/dhcp-server/windows.ps1` (réécrit) :
  * réseau servi = celui de la plage demandée, cherché dans le plan d'adressage (`$Lab.subnets`, maintenant transmis
    à toutes les VM d'un réseau pfSense) ; sans plage : réseau de la VM, .100 à .200. Plage hors de tout réseau : erreur claire ;
  * **même identifiant d'étendue** pour la création et les options ; étendue existante réutilisée (nouvel essai sans échec) ;
  * options : 003 = passerelle pfSense **du réseau servi**, 006 = IP de la VM si elle est contrôleur de domaine ou serveur DNS
    (sinon son DNS), 015 = domaine demandé, sinon **domaine AD de la VM**, sinon lab.local (défaut du paramètre vidé) ;
    `Set-DhcpServerv4OptionValue -Force` (pas d'échec si le DNS ne répond pas encore) ;
  * **autorisation AD toujours tentée**, même si les options ont échoué : `Add-DhcpServerInDC` avec le **FQDN**
    (nom.domaine), groupes de sécurité DHCP créés, nouvel essai toutes les 15 s pendant 10 min, message dans le journal,
    service redémarré ; si AD DS est installé après le DHCP sur la même VM, l'autorisation est faite par un hook au
    démarrage qui suit la promotion ;
  * échec final explicite (« Serveur DHCP incomplet : … ») au lieu d'une erreur de cmdlet.
* `features/dhcp-server/linux.sh` : même correction (le script ne servait que le réseau de la VM et aurait produit un
  dhcpd.conf invalide avec une plage d'un autre réseau) ; déclaration vide du réseau de la carte, exigée par isc-dhcp-server.
* Lanceur : `lab.json` / `lab.env` contiennent le plan d'adressage (`subnets` / `LAB_SUBNETS`) pour les VM des réseaux pfSense.
* **Pour Julien (agent, pas modifié)** : accents illisibles dans `lab-init.log` (« d�marrage »). `*>> $Log` écrit la sortie
  des scripts avec l'encodage par défaut de PowerShell 5.1, alors que `Log` écrit en UTF-8. Piste : en tête de `lab-init.ps1`,
  `[Console]::OutputEncoding = [Text.Encoding]::UTF8; $OutputEncoding = [Text.Encoding]::UTF8;`
  `$PSDefaultParameterValues['Out-File:Encoding'] = 'utf8'` (ce dernier règle `>>` sous PowerShell 5.1).
* Erreurs déterministes : l'agent refait toujours 3 essais espacés d'une minute (dans `lab-init.ps1`). Les contrôles
  du script échouent maintenant tout de suite avec un message clair ; supprimer les essais inutiles demanderait une
  convention dans l'agent (ex. code de sortie 2 = « ne pas réessayer »), à décider avec Julien.

## 2026-11-05 (2) — Serveur DHCP : « aucun réseau connu (réseaux : ) » (retour de Julien, côté François)
Cause : le plan d'adressage (`subnets` de `lab.json`) est écrit par le **lanceur** du PC qui crée la VM. Un lanceur
d'avant la publication de 14 h ne l'écrit pas : la liste reçue était vide, et le script refusait la plage 10.10.20.50.
Le lanceur actuel l'écrit bien (test ajouté : VM ajoutée à un environnement où pfSense existe déjà → `subnets` complet).
* `features/dhcp-server/windows.ps1` et `linux.sh` : liste absente → **avertissement dans le journal**, réseau servi déduit de
  la plage (même masque que la VM, passerelle = première adresse, convention de pfSense dans VM Factory), et on continue.
  Le journal affiche maintenant la plage demandée et les réseaux reçus. Erreurs de paramètres : `exit 2`.
* `agents/windows/lab-init.ps1` (**fichier de Julien**, modifié à sa demande, pris en compte au prochain build de l'image) :
  code de sortie **2** d'un script de fonctionnalité = erreur de paramètres, **pas de nouvel essai** (plus d'attente de
  2 × 60 s pour une erreur qui se reproduirait à l'identique). Les images actuelles réessaient comme avant.
* Vérification dans une VM : `C:\ProgramData\LabInit\current\lab.json` doit contenir `"subnets"` avec les trois réseaux.

## 2026-11-06 — Extension de C:, agent prêt pour les images finales (côté François)
* `features/default-account/windows.ps1` : crée la tâche planifiée **VMFactory-ExtendC** (SYSTEM, au démarrage) qui étend
  C: au maximum quand le disque a été agrandi dans le lanceur (journal `C:\ProgramData\LabInit\extend-c.log`).
  Ne marche que si **C: est la dernière partition du disque** : voir docs/IMAGES-FINALES.md (partition de récupération).
  Seules les VM créées après la publication ont la tâche. Retour arrière : revenir au commit précédent + `catalog`.
* `agents/windows/lab-init.ps1` (**fichier de Julien**, pris en compte au prochain build des images) : sortie des scripts
  en UTF-8 (accents du journal), libellés « Compte de connexion » et « Outils invités » dans l'avancement.
  Avec le code 2 (2026-11-05), l'agent est prêt pour les images finales.

## 2026-11-06 (2) — Mot de passe des modèles Windows : P@ssw0rd
* `templates/win-11/template.toml`, `templates/win-server-2025/template.toml` : `password = "P@ssw0rd"` (images définitives
  de Julien). Le mot de passe est figé dans meta.json à la publication : les images actuelles gardent `P@ssw0rdlabo`.
* `tools/model/prepare-model.ps1` : mot de passe par défaut `P@ssw0rd` ; refuse de lancer sysprep si l'agent n'est pas à
  jour (`code 2` absent) ou si une partition se trouve après C: (agrandissement du disque impossible).
* docs/IMAGES-FINALES.md : étapes 5 et 6 par le CD d'outils (`tools/make-model-iso.sh` → PREPARER.cmd), contrôle du disque
  par `tools/check-disk.sh` avant publication.

## 2026-11-16 — Domaine par défaut : labo.local (demande du professeur)
* `lab.local` remplacé par `labo.local` partout où c'était le domaine par défaut : pfSense (config générée et config-base),
  `features/ad-ds`, `ad-join`, `dns-server`, `dhcp-server` (windows.ps1, linux.sh, feature.toml), agent Linux (`search`),
  preseeds Debian. Les VM existantes ne changent pas ; un domaine saisi dans le lanceur reste prioritaire.
* `tools/check-disk.sh` : vérifie aussi que l'agent de l'image est à jour (« code 2 » dans lab-init.ps1).

## 2026-11-16 : image finale Windows 11 (retour de Julien)
* `templates/win-11/template.toml` : compte du modèle `user = "labo"` (et non plus `student`), comme dans l'image fabriquée.
* `docs/IMAGES-FINALES.md` : étape « Nettoyer » sans `Dism /ResetBase` (sysprep de Windows 11 échouait ensuite : 0x800F0975) ;
  compte Windows 11 = `labo`. `docs/WINDOWS.md` : même correction du compte.
* `features/default-account/windows.ps1` : bouton d'alimentation = arrêt (`powercfg PBUTTONACTION 3`, `shutdownwithoutlogon`),
  pour que « Arrêter » (VirtualBox ou lanceur) éteigne bien Windows.
* Lanceur (`internal/hv/vbox.go`) : arrêt d'une VM Windows forcé après 4 minutes au lieu de 60 s (un contrôleur de domaine
  met plus d'une minute à s'arrêter ; le couper en plein arrêt risque d'abîmer l'AD).
* `features/default-account/windows.ps1` : plus de sortie anticipée quand aucun compte supplémentaire n'est demandé
  (Windows 11, dont le compte du modèle est déjà `labo`) : le réglage du bouton d'alimentation et la tâche VMFactory-ExtendC
  n'étaient jamais faits sur Windows 11 (arrêt inopérant, C: non agrandi).
* Lanceur (`internal/plan/plan.go`) : scripts `feature-*.ps1` copiés avec un BOM UTF-8 (Windows PowerShell 5.1 les lisait
  en ANSI : accents déformés dans `lab-init.log`). Aucun changement des scripts eux-mêmes.

## 2026-11-18 : ajout de logiciels dans une VM existante
* `features/default-account/windows.ps1` : le compte Administrateur intégré (SID …-500) est activé avec le mot de passe
  du lanceur et caché de l'écran de connexion quand il est désactivé (Windows 11). La partie « Ajouter des logiciels »
  du lanceur l'utilise via les outils invités : c'est le seul compte dont les commandes ainsi lancées ont les droits
  complets (testé : `whoami /groups` → S-1-16-12288). Sans effet sur Windows Server (déjà actif).
* Lanceur (`internal/hv/guest.go`, `internal/deploy/scripts.go`) : copie et exécution de scripts par
  `VBoxManage guestcontrol` / `vmrun runProgramInGuest`, journal dans `C:\ProgramData\VMFactory\logs\<script>.log`.

## 2026-11-18 (2) : retours du professeur (fonctionnalités Windows Server)
* `features/ad-ds/feature.toml` : `conflicts = ["ad-join", "dns-server"]`. Dans le formulaire, cocher « Active Directory »
  grise « Joindre un domaine » et « Serveur DNS » (et inversement) ; le lanceur refuse aussi la combinaison. Le contrôleur
  installe déjà son DNS. Aucun changement des scripts `windows.ps1`.
* `features/ad-join/feature.toml` : libellés « Compte utilisateur du domaine (ex. Administrateur) » et « Mot de passe de
  l'utilisateur (vide = mot de passe par défaut) ». Clés et valeurs par défaut inchangées.

## 2026-11-19 : « Serveur web » réservé à Windows
* `features/web-server/linux.sh` supprimé : sous Debian, la partie 4 propose Nginx et Apache (doublon). La fonctionnalité
  ne s'affiche donc plus que pour Windows Server (IIS). `windows.ps1` inchangé ; `feature.toml` : description « IIS… ».
* Une VM Debian créée avec cette option garde son nginx ; si elle est recréée par « Mettre à jour », l'option est
  retirée (message dans le journal) au lieu d'un refus.

## 2026-11-19 (2) : retours du professeur (lignes 20 à 22)
* `features/ad-join/feature.toml` : libellés raccourcis « Compte utilisateur du domaine » et « Mot de passe de
  l'utilisateur » (sans parenthèses). Clés et valeurs par défaut inchangées.
* Incompatibilités AD / jonction / DNS : l'option est seulement grisée (infobulle au survol), sans texte d'avertissement.

## 2026-11-30 — Domaine par défaut : labo.internal (demande de François)
* `labo.local` remplacé par `labo.internal` partout où c'était le domaine par défaut. `.internal` est le suffixe réservé
  aux réseaux privés ; `.local` est normalement réservé au mDNS.
* Fichiers Windows touchés : `features/ad-ds/feature.toml` et `windows.ps1`, `features/ad-join/feature.toml` et
  `windows.ps1`, `features/dhcp-server/feature.toml` et `windows.ps1`, `features/dns-server/feature.toml` et
  `windows.ps1` (valeur par défaut seulement, aucune logique modifiée). Côté lanceur : pfSense (`plan/pfsense.go`,
  `templates/pfsense/config-base.xml`), zone DNS par défaut (`plan/plan.go`).
* Aucune image Windows à refaire : les valeurs par défaut viennent des fonctionnalités, envoyées à chaque création.
* Annuler : remplacer `labo.internal` par `labo.local` dans ces fichiers, puis `./tools/vmfactory catalog`.
* Vérifié : tests automatiques du lanceur, `tools/verifier.sh`. À vérifier sur une VM : `Get-ADDomain` = `labo.internal`.

## 2026-11-30 (2) — Familles Linux et CD d'outils (ajout d'autres Linux)
* `features/default-account/feature.toml` : ajout de `families = ["debian", "ubuntu", "redhat"]` (concerne seulement
  `linux.sh` ; le script Windows n'est pas touché).
* `tools/make-model-iso.sh` : le CD d'outils contient aussi `preparer.sh` et l'agent Linux. Rien ne change pour
  PREPARER.cmd ni pour les fichiers Windows du CD.
* Annuler : retirer ces lignes. Vérifié : `tools/verifier.sh`, tests du lanceur.

