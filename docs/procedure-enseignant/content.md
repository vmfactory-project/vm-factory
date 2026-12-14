## À lire d'abord : comment fonctionnent les images

Ce document explique, pas à pas, comment fabriquer ou mettre à jour une image de VM Factory, sans rien connaître d'avance du projet. Une **image** est un fichier disque (`.vmdk`) qui contient un système prêt à l'emploi. Le lanceur des étudiants le télécharge une seule fois, puis crée à partir de lui autant de machines virtuelles (VM) que nécessaire. Au premier démarrage, un petit programme installé dans l'image, l'**agent LabInit**, configure chaque VM : nom, adresse IP, compte, fonctionnalités cochées dans le lanceur (Active Directory, DHCP, DNS, web…).

### Où se trouvent les choses

| Élément | Emplacement |
| --- | --- |
| Serveur | `srv-vmfactory` (Debian 13, adresse `192.0.2.10`), accessible en SSH par le VPN de l'établissement, compte `labo` |
| Projet (dépôt git) | `~/vmfactory` sur le serveur, version taguée `v1.0` |
| Site de téléchargement | `https://vmfactory.labo.internal` (lanceur, catalogue, images) |
| Images publiées | `~/vmfactory/server/www/templates/<modèle>/<version>/disk.vmdk` + `meta.json` |
| Description de chaque modèle | `~/vmfactory/templates/<modèle>/template.toml` (nom, compte, matériel, ISO) |
| Outil de fabrication et de publication | `~/vmfactory/tools/vmfactory` (commandes `check`, `build`, `publish`, `list`, `prune`, `catalog`, `new-script`) |
| Logiciels installables dans les VM (partie 4 du lanceur) | `~/vmfactory/scripts/<logiciel>/` : un dossier par logiciel (chapitre 5) |
| Outils de maintenance | `~/vmfactory/tools/verifier.sh` (vérifie tout le projet sans rien modifier) et `~/vmfactory/tools/deploy.sh` (installe une nouvelle version livrée en zip) ; mode d'emploi dans `~/vmfactory/docs/MAINTENANCE.md` |
| Lanceur des élèves | Programmes `vmfactory-windows-amd64.exe` et `vmfactory-linux-amd64`, compilés sur le serveur (chapitre 6) et téléchargés depuis le site |

### Les cinq images et leur méthode de fabrication

| Modèle (identifiant) | Méthode | Où | Durée | Version publiée (v1.0) |
| --- | --- | --- | --- | --- |
| Windows 11 (`win-11`) | Installation à la main + CD d'outils PREPARER | PC avec VirtualBox | ½ journée | 20261116.1435 |
| Windows Server 2025 (`win-server-2025`) | Installation à la main + CD d'outils PREPARER | PC avec VirtualBox | ½ journée | 20261116.1303 |
| Debian 13 CLI (`debian-cli`) | Automatique (Packer) | Serveur | 15 min | voir `./tools/vmfactory list` (refabriquée le 18/11) |
| Debian 13 GUI (`debian-gui`) | Automatique (Packer) | Serveur | 30 min | 20261116.1542 |
| pfSense 2.9.0 (`pfsense`) | Installation à la main + script post-install | PC avec VirtualBox | 1 heure | 20261106.1525 |

Une version d'image est la date et l'heure de publication en temps universel (UTC) : `20261116.1435` = 16/11/2026 à 14 h 35 UTC (15 h 35 à Paris). Le numéro de version du lanceur, lui, est à l'heure de Paris.

### Comment lire ce document

1. Lire les règles d'or et la liste du matériel nécessaire.
2. Aller au chapitre de l'image à refaire.
3. Pour Windows et pfSense : terminer par « Envoyer un disque au serveur et le publier ». Debian se publie directement depuis le serveur (chapitre 3).
4. Dans tous les cas : « Tester une image publiée », puis « Revenir en arrière, faire le ménage, enregistrer ».
5. Pour ajouter un nouveau système Linux (Linux Mint, AlmaLinux, Ubuntu, ou une nouvelle version majeure) : « Ajouter un autre Linux ». Pour ajouter un logiciel que les élèves installeront dans leurs VM : chapitre 5. Pour livrer une nouvelle version du projet sur le serveur et dans les lanceurs : chapitre 6.
6. Pour planifier l'entretien de l'année : « Maintenance courante ».

Chaque commande est écrite sur sa propre ligne, prête à être tapée. Les commandes du PC sont données **pour Windows (PowerShell) en premier, puis pour Linux** ; les commandes du serveur et des VM sont les mêmes pour tout le monde.

> **Une publication ne casse rien.** L'ancienne version d'une image reste sur le serveur. Les élèves reçoivent toujours la version la plus récente, et revenir à la précédente prend une minute (voir « Revenir en arrière »).

### Ce qui ne demande PAS de refaire une image

Beaucoup de réglages sont appliqués par le lanceur ou par l'agent à la création des VM, pas par l'image. Les modifier ne demande qu'une mise à jour du dépôt sur le serveur, sans refabrication :

- les fonctionnalités cochables (AD, DHCP, DNS, web, jonction au domaine…) : dossier `features/` ;
- la configuration de pfSense (interfaces, règles, DNS de sortie) : générée par le lanceur, réglages dans `config/vmfactory.toml` ;
- le compte par défaut des VM et le domaine par défaut (`labo.internal`) ;
- les logiciels que les élèves installent dans leurs VM (partie 4 du lanceur) : dossier `scripts/`, publié par `./tools/vmfactory catalog` (chapitre 5) ;
- le lanceur lui-même (chapitre 6).

On refait une image pour mettre à jour le système (correctifs de sécurité, nouvelle version de Windows, Debian ou pfSense) ou pour changer ce qui est installé dedans.

## Les règles d'or

Elles viennent toutes d'erreurs réellement rencontrées pendant la fabrication des images.

1. **Une VM de fabrication éteinte à la fin ne doit JAMAIS être redémarrée.** Windows s'éteint seul après sysprep, pfSense après `poweroff` : un seul redémarrage et l'image est à refaire.
2. **Sysprep ne se lance qu'une fois, et seulement par PREPARER.cmd.** Sysprep est l'outil Microsoft qui efface l'identité de la machine pour pouvoir la copier.
3. **Ne jamais lancer `Dism /Online /Cleanup-Image /StartComponentCleanup /ResetBase`.** Sur Windows 11, sysprep échoue ensuite (erreur 0x800F0975).
4. **C: doit être la dernière partition du disque**, sinon le lanceur ne peut pas l'agrandir. La partition de récupération (Recovery) créée par l'installation de Windows est supprimée à la main. PREPARER.cmd refuse de continuer s'il reste une partition après C:.
5. **Garder une VM « maîtresse » par Windows, jamais passée au sysprep.** On lance PREPARER sur un clone de cette VM. Pour la mise à jour suivante, on repart de la VM maîtresse au lieu de tout réinstaller.
6. **Windows s'installe toujours avec un compte local**, jamais avec un compte Microsoft.
7. **Toujours vérifier un disque Windows avec `check-disk.sh` avant de le publier.** Il doit afficher « disque prêt à être publié ».
8. **Les disques voyagent en `.vmdk` compressé**, par `rsync --inplace` via le VPN, et on compare la taille des deux côtés avant de publier.
9. **La publication se fait toujours depuis le serveur**, avec `./tools/vmfactory publish`, jamais en copiant des fichiers à la main dans `server/www`.
10. **Aucune clé privée dans git ni dans un message.** `server/certs/vmfactory.key` reste sur le serveur, `server/caddy_data.tgz` reste hors de git.

### Comptes des images

| Image | Compte dans l'image (`template.toml`) | Compte des VM créées par le lanceur |
| --- | --- | --- |
| Windows 11 | `labo` (administrateur local) | `labo` et `Administrateur` (compte intégré, activé par la fonctionnalité `default-account`, avec le mot de passe saisi dans le lanceur) |
| Windows Server 2025 | `Administrateur` | `labo` (créé en plus) et `Administrateur` |
| Debian 13 CLI et GUI | `student` (compte de fabrication) | renommé en `labo` par l'agent |
| pfSense 2.9 | `admin` | `admin`, mot de passe choisi dans le lanceur |

Les mots de passe sont définis dans le `template.toml` de chaque modèle et affichés dans le lanceur : ne pas les écrire dans ce document. Si on les change, il faut les changer à la fois dans l'image et dans son `template.toml`. Le `template.toml` est figé dans `meta.json` au moment de la publication : le modifier **avant** de publier.

## Ce qu'il faut avant de commencer

| Élément | Détail |
| --- | --- |
| Un PC | **Windows 10 ou 11** (cas principal de ce document) ou **Linux**, avec **VirtualBox 7** installé et environ 150 Go libres pour une image Windows (VM maîtresse, clone, disque compressé) |
| Le VPN de l'établissement | Actif pendant toute la session : le serveur n'est joignable en SSH que par le VPN |
| Accès au serveur | Compte `labo` sur `192.0.2.10`, mot de passe donné par l'administrateur du serveur |
| ISO Windows | Windows 11 Pro et Windows Server 2025 Standard (avec expérience utilisateur), en français |
| ISO pfSense | pfSense CE 2.9.0, Netgate Installer, amd64 (fournie par l'équipe pédagogique ; vérifier son empreinte SHA-256) |
| Debian | Rien à préparer : le serveur télécharge lui-même l'ISO officielle la plus récente |

> **Sous Windows, VirtualBox et Hyper-V.** Si Hyper-V, WSL2 ou « Intégrité de la mémoire » sont actifs sur le PC, VirtualBox fonctionne mais devient très lent, et l'installation de Windows dure beaucoup plus longtemps. Les désactiver le temps de la fabrication, puis redémarrer le PC.

### Installer les outils du PC

**Windows.** Ouvrir PowerShell (Windows Terminal) et installer les outils avec `winget` :

```
winget install --id SoftwareFreedomConservancy.QEMU -e
winget install --id WinSCP.WinSCP -e
winget install --id Python.Python.3.12 -e
ssh -V
```

QEMU fournit `qemu-img` (compression du disque), WinSCP sert à envoyer le disque au serveur (avec reprise si la connexion coupe), Python ne sert que pour pfSense. `ssh -V` doit afficher une version : le client OpenSSH est inclus dans Windows 10 et 11 (sinon : Paramètres → Applications → Fonctionnalités facultatives → Client OpenSSH). `curl.exe` est aussi inclus dans Windows. Fermer puis rouvrir PowerShell après les installations.

**Linux.**

```
sudo apt install -y qemu-utils rsync git xorriso
```

### Récupérer le projet sur son PC

- **Windows :** il n'y a rien à récupérer. Le dépôt de référence reste sur le serveur : on y travaille par SSH (VPN actif), et le CD d'outils se télécharge depuis le site de l'établissement (voir plus bas).
- **Linux :** pour avoir une copie à jour du dépôt sur son PC (VPN actif) : `git clone labo@192.0.2.10:vmfactory ~/vmfactory` la première fois, puis `cd ~/vmfactory && git pull`.

### Travailler sur le serveur : tmux

Les fabrications et publications durent de quelques minutes à une demi-heure. On les lance dans **tmux** : elles continuent même si la connexion SSH coupe. Les deux commandes sont identiques sous Windows (PowerShell) et sous Linux :

```
ssh labo@192.0.2.10
tmux attach -t build 2>/dev/null || tmux new -s build
```

La première commande ouvre une session sur le serveur ; la deuxième se rattache à la session « build », ou la crée.

| Touches dans tmux | Effet |
| --- | --- |
| `Ctrl+B` puis `D` | Se détacher : le travail continue, on peut fermer le terminal |
| `Ctrl+B` puis `[` | Remonter dans l'historique (flèches), `Q` pour sortir |
| `Ctrl+B` puis `C` / `0`, `1`… | Nouvelle fenêtre / passer d'une fenêtre à l'autre |

Utiliser PowerShell ou un terminal SSH depuis le PC plutôt que la console web de Proxmox, qui affiche des caractères parasites avec tmux.

### Le CD d'outils (Windows et Linux installés à la main)

Il contient `PREPARER.cmd`, l'agent LabInit à jour (`lab-init.ps1`, `install-agent.ps1`), le nettoyage (`cleanup.ps1`) et le fichier de réponses de sysprep pour Windows ; `preparer.sh` et l'agent Linux (`lab-init.sh` et ses deux services) pour les Linux installés à la main (chapitre « Ajouter un autre Linux »). Toujours le refaire juste avant une fabrication : un CD fabriqué avec un dépôt ancien embarque un ancien agent, et PREPARER refuse de continuer.

**Windows : fabriquer le CD sur le serveur, puis le télécharger.** Sur le serveur (`ssh labo@192.0.2.10`) :

```
cd ~/vmfactory
bash tools/make-model-iso.sh
cp work/model-tools.iso server/www/model-tools.iso && chmod 644 server/www/model-tools.iso
```

Puis, dans PowerShell sur le PC (le `-k` accepte le certificat de l'établissement ; on peut aussi ouvrir l'adresse dans le navigateur) :

```
curl.exe -k -o "$env:USERPROFILE\model-tools.iso" https://vmfactory.labo.internal/model-tools.iso
```

Depuis un PC Linux, sans copie du dépôt : `curl -k -o ~/model-tools.iso https://vmfactory.labo.internal/model-tools.iso`.

Enfin, retirer le fichier du site (sur le serveur) : `rm ~/vmfactory/server/www/model-tools.iso`.

**Linux : fabriquer le CD sur son PC.**

```
cd ~/vmfactory && git pull
bash tools/make-model-iso.sh
```

Le message « OK : work/model-tools.iso » confirme la fabrication.

## Chapitre 1 : Windows 11

Résultat attendu : un fichier `.vmdk` de Windows 11, généralisé (sysprep), prêt à être envoyé au serveur.

### A. Créer la VM maîtresse dans VirtualBox

1. Nouvelle VM nommée `MODELE-win11`, ISO de Windows 11, cocher **Skip Unattended Installation** (sauter l'installation automatique de VirtualBox).
2. Matériel : 2 processeurs, 4096 Mo de mémoire, disque **VMDK dynamique de 64 Go**, un seul fichier, sans instantané.
3. Système : **EFI décoché** (démarrage BIOS), TPM sur **Aucun**.
4. Stockage : disque sur un contrôleur **SATA (AHCI)**.
5. Réseau : carte 1 en NAT, Intel PRO/1000 MT Desktop.

### B. Installer Windows 11

1. Démarrer la VM. Si « Press any key to boot » s'affiche, appuyer sur une touche.
2. Windows 11 refuse une VM sans TPM ni Secure Boot. Au premier écran de l'installation, appuyer sur **Maj + F10** : une fenêtre noire s'ouvre. Y taper les trois commandes ci-dessous, une par une, puis la fermer.
3. Continuer : édition Windows 11 Pro, clavier et formats français.
4. Compte local : choisir « Configurer pour une utilisation professionnelle ou scolaire » (« Pour l'école »), puis « Options de connexion » → « Joindre un domaine à la place ». Nom du compte et mot de passe : ceux du `template.toml`.

```
reg add HKLM\SYSTEM\Setup\LabConfig /v BypassTPMCheck /t REG_DWORD /d 1 /f
reg add HKLM\SYSTEM\Setup\LabConfig /v BypassSecureBootCheck /t REG_DWORD /d 1 /f
reg add HKLM\SYSTEM\Setup\LabConfig /v BypassCPUCheck /t REG_DWORD /d 1 /f
```

### C. Mettre à jour Windows

Lancer Windows Update et recommencer jusqu'à ce qu'il n'y ait plus rien à installer (plusieurs redémarrages). Ne rien installer depuis le Microsoft Store. Ne **pas** installer les Guest Additions VirtualBox ni les VMware Tools : le lanceur installe les bons outils à la création de chaque VM, selon l'hyperviseur de l'élève. Si elles ont été installées pour le confort pendant la fabrication, les désinstaller avant le clone de l'étape F.

### D. Mettre C: en dernière partition

Dans PowerShell ouvert en administrateur :

```
Get-Partition -DiskNumber 0 | Format-Table PartitionNumber, DriveLetter, Type, Size, Offset
```

Si une partition Recovery (environ 1 Go) se trouve **après** C:, la supprimer. Ligne par ligne :

```
reagentc /disable
diskpart
list disk
select disk 0
list partition
```

Repérer le numéro de la partition Recovery (la dernière, environ 1 Go). Dans l'exemple, c'est la partition 3 : **mettre le numéro lu à l'écran**.

```
select partition 3
delete partition override
select volume C
extend
exit
reagentc /enable
reagentc /info
Get-PartitionSupportedSize -DriveLetter C
```

Résultats attendus : `reagentc /info` indique « Enabled » avec un emplacement sur C: ; `SizeMax` est égal à la taille actuelle (plus aucun espace bloqué).

### E. Ce qu'il ne faut PAS faire

Pas de `Dism … /ResetBase` (règle d'or n°3). Le nettoyage utile est fait par `cleanup.ps1`, lancé par PREPARER. Facultatif : `cleanmgr /sagerun:1` et `Remove-Item C:\Windows\Temp\* -Recurse -Force -ErrorAction SilentlyContinue`.

### F. Cloner la VM maîtresse

1. Éteindre proprement la VM (Démarrer → Arrêter).
2. Dans VirtualBox : clic droit sur `MODELE-win11` → Cloner → nom `win11-a-publier`, clone intégral, « Générer de nouvelles adresses MAC ».
3. La VM maîtresse n'est plus touchée. Toute la suite se fait sur le clone.

### G. Lancer PREPARER.cmd sur le clone

1. Insérer le CD d'outils dans le clone : Configuration → Stockage → lecteur optique → choisir `model-tools.iso` (à la place de l'ISO de Windows) : le fichier téléchargé sous Windows, ou `work/model-tools.iso` sous Linux.
2. Démarrer le clone, ouvrir le lecteur MODELTOOLS, double-cliquer sur `PREPARER.cmd` et accepter l'élévation.
3. Le script fait 5 étapes : copie des fichiers, installation de l'agent LabInit (avec ses réglages : pas de Ctrl+Alt+Suppr, Bureau à distance, pas de mise en veille), nettoyage (mises à jour automatiques coupées, stockage réservé désactivé, pas de chiffrement automatique), vérifications, puis sysprep.
4. Attendre : le clone **s'éteint tout seul**, sans message d'erreur. C'est la preuve que tout s'est bien passé.
5. VM éteinte : retirer le CD du lecteur dans la configuration. **Ne plus jamais démarrer ce clone.**

Le disque à publier est le fichier `.vmdk` du clone : sous Windows `%USERPROFILE%\VirtualBox VMs\win11-a-publier\win11-a-publier.vmdk`, sous Linux `~/VirtualBox VMs/win11-a-publier/win11-a-publier.vmdk`. Suite : « Envoyer un disque au serveur et le publier », avec le modèle `win-11`.

### Mettre à jour une image existante (méthode rapide)

1. Démarrer la VM maîtresse `MODELE-win11`, faire Windows Update jusqu'au bout, l'éteindre.
2. Supprimer l'ancien clone `win11-a-publier` (clic droit → Supprimer → supprimer tous les fichiers).
3. Refaire le CD d'outils (dépôt à jour), puis les étapes F et G.

Une heure suffit, au lieu d'une demi-journée pour une installation complète.

## Chapitre 2 : Windows Server 2025

Même procédure que Windows 11 (chapitre 1), avec les différences suivantes.

| Point | Windows Server 2025 | Windows 11 |
| --- | --- | --- |
| Nom de la VM maîtresse | `MODELE-server2025` | `MODELE-win11` |
| Disque virtuel | VMDK dynamique de 60 Go | VMDK dynamique de 64 Go |
| Édition | Standard (expérience de bureau), avec interface graphique | Pro |
| Contournement TPM (Maj + F10) | Inutile | Nécessaire |
| Compte | Mot de passe du `template.toml` donné au compte `Administrateur` à la fin de l'installation | Compte local `labo` ; le compte `Administrateur` intégré est activé à la création de chaque VM |
| Modèle à publier | `win-server-2025` | `win-11` |

Le reste est identique : Windows Update complet, suppression de la partition Recovery, clone, PREPARER.cmd, extinction automatique, envoi et publication.

### Rôles du serveur

N'installer **aucun rôle** dans l'image (ni AD DS, ni DHCP, ni DNS, ni IIS) : chaque fonctionnalité cochée dans le lanceur installe et configure son rôle à la création de la VM. Une image sans rôle reste propre pour toutes les VM Server, y compris celles qui ne sont pas contrôleurs de domaine.

### Comportements normaux d'une VM Server créée depuis l'image

- Un contrôleur de domaine met 3 à 5 minutes à démarrer avec 2 processeurs et 4 Go. Les tuiles du Gestionnaire de serveur sont rouges les premières minutes, puis vertes.
- Il met 1 à 2 minutes à s'arrêter. Le lanceur attend jusqu'à 4 minutes avant de forcer l'extinction.
- La demande Ctrl+Alt+Suppr à l'ouverture de session est désactivée par PREPARER (réglage `DisableCAD`) : rien à faire à la main.

## Chapitre 3 : Debian 13 (CLI et GUI)

La fabrication est entièrement automatique et se fait **sur le serveur** avec Packer et QEMU : le serveur télécharge la dernière ISO officielle de Debian 13, l'installe sans intervention (fichier `templates/<modèle>/preseed.cfg`), puis y ajoute l'agent LabInit et les réglages du projet (`builders/debian/provision.sh`). Pour mettre à jour une Debian (correctifs de sécurité), il suffit de refabriquer et republier. CLI = ligne de commande, GUI = interface graphique.

### A. Vérifier le serveur

```
ssh labo@192.0.2.10
cd ~/vmfactory && git status
ls -l /dev/kvm
./tools/vmfactory check
df -h ~
```

Résultats attendus : `git status` indique « rien à valider » (pas de modification oubliée) ; `/dev/kvm` existe (virtualisation matérielle) ; `check` affiche tout en `[OK]` ; au moins 40 Go libres.

### B. Fabriquer et publier la Debian CLI

```
tmux attach -t build 2>/dev/null || tmux new -s build
cd ~/vmfactory
./tools/vmfactory build debian-cli 2>&1 | tee ~/build-debian-cli.log
```

La fabrication dure environ 15 minutes. Comme la GUI, la CLI installe les Guest Additions officielles de VirtualBox : elles sont indispensables à la partie 4 du lanceur (installer un logiciel dans une VM). Résultat attendu à la fin : `Build OK : …/work/debian-cli/<version>/disk.qcow2`. Vérifier les Guest Additions avant de publier :

```
grep -E "Guest Additions VirtualBox .* installées|AVERTISSEMENT : Guest" ~/build-debian-cli.log
```

La commande doit afficher « installées » ; sinon **ne pas publier** (voir le dépannage). Une Debian CLI créée avec une ancienne image sans Guest Additions ne peut pas recevoir de logiciel : il faut recréer la VM avec la nouvelle image. Puis :

```
./tools/vmfactory publish debian-cli
./tools/vmfactory list
```

`publish` convertit le disque en VMDK compressé (quelques minutes) ; `list` doit montrer la nouvelle version dans « publié ».

### C. Fabriquer et publier la Debian GUI

```
./tools/vmfactory build debian-gui 2>&1 | tee ~/build-debian-gui.log
grep -E "Guest Additions VirtualBox .* installées|AVERTISSEMENT : Guest" ~/build-debian-gui.log
```

La fabrication dure environ 30 minutes. La version GUI installe pendant la fabrication les Guest Additions officielles de VirtualBox (dernière version stable, téléchargée sur download.virtualbox.org) : écran qui s'adapte à la fenêtre et presse-papiers partagé. La commande `grep` doit afficher « Guest Additions VirtualBox 7.x.x installées ». Si elle affiche un avertissement ou rien, **ne pas publier** et lire la fin du journal (`tail -40 ~/build-debian-gui.log`). Sinon :

```
./tools/vmfactory publish debian-gui
./tools/vmfactory list
```

### D. Ce que contient l'image

| Réglage | Fichier |
| --- | --- |
| Installation de base, paquets, compte de fabrication, domaine `labo.internal` | `templates/debian-cli/preseed.cfg`, `templates/debian-gui/preseed.cfg` |
| Outils invités (open-vm-tools, Guest Additions), clavier AZERTY, agent LabInit, agrandissement du disque (growpart), fichier d'échange, bouton d'alimentation = extinction (Xfce), NetworkManager tenu à l'écart de eth0 | `builders/debian/provision.sh` |
| Nettoyage final (identité de la machine, journaux, espace libre) | `builders/debian/cleanup.sh` |
| Nom affiché, matériel par défaut, ISO | `templates/debian-cli/template.toml`, `templates/debian-gui/template.toml` |

Pour ajouter un logiciel à toutes les Debian, l'ajouter dans `provision.sh` (ligne `apt-get install -y …`), enregistrer dans git, refabriquer et republier.

### E. Passer à une nouvelle version majeure de Debian

Dans les deux `template.toml`, section `[iso]` : adapter le motif `pattern = 'debian-13\.…'` (et l'adresse `base_url` si Debian déplace ses fichiers), puis le nom affiché (`name`, `name_en`, `description`). Le nom est figé dans l'image au moment de la publication : modifier les `template.toml` **avant** de publier.

### F. Si Packer doit être réinstallé (nouveau serveur)

```
sudo apt install -y qemu-system-x86 qemu-utils xorriso tmux
wget -O ~/hashicorp.asc https://apt.releases.hashicorp.com/gpg
sudo cp ~/hashicorp.asc /usr/share/keyrings/hashicorp.asc
echo "deb [signed-by=/usr/share/keyrings/hashicorp.asc] https://apt.releases.hashicorp.com $(. /etc/os-release; echo $VERSION_CODENAME) main" | sudo tee /etc/apt/sources.list.d/hashicorp.list
sudo apt update && sudo apt install -y packer
sudo usermod -aG kvm labo
```

Après la dernière commande, se déconnecter puis se reconnecter.

## Chapitre 4 : pfSense 2.9

pfSense s'installe à la main dans VirtualBox sur un PC. Un script dépose ensuite dans le système installé la configuration de base du projet et l'agent `labinit.sh`, puis le disque est publié depuis le serveur. La configuration réelle de chaque pfSense (interfaces, adresses, règles, DHCP, relais, mot de passe) est générée par le lanceur à la création : l'image ne contient que la base.

### A. Mettre les fichiers du projet à disposition du PC

Sur le serveur (même commande pour tous) :

```
cd ~/vmfactory
mkdir -p server/www/pfbuild
cp templates/pfsense/post-install.sh templates/pfsense/config-base.xml agents/freebsd/labinit.sh server/www/pfbuild/
```

**Windows.** Dans PowerShell, sur le PC, télécharger les trois fichiers dans un dossier vide, noter l'adresse IP du PC, puis lancer un petit serveur web :

```
mkdir $env:USERPROFILE\pfbuild; cd $env:USERPROFILE\pfbuild
foreach ($f in "post-install.sh","config-base.xml","labinit.sh") { curl.exe -k -O https://vmfactory.labo.internal/pfbuild/$f }
ipconfig
python -m http.server 8000
```

`ipconfig` sert à noter l'adresse IPv4 de la carte réseau du PC (par exemple 192.168.10.2). Au premier lancement, le pare-feu Windows demande une autorisation pour Python : accepter. Le serveur web reste lancé jusqu'à la fin de l'étape C.

**Linux.**

```
mkdir -p ~/pfbuild && cd ~/pfbuild
for f in post-install.sh config-base.xml labinit.sh; do wget --no-check-certificate https://vmfactory.labo.internal/pfbuild/$f; done
ip -4 addr
python3 -m http.server 8000
```

`ip -4 addr` sert à noter l'adresse IP du PC. Le serveur web reste lancé jusqu'à la fin de l'étape C.

### B. Créer la VM et installer pfSense

1. Nouvelle VM `pfsense-build` : type BSD, FreeBSD 64 bits, 1 processeur, 1024 Mo, EFI décoché.
2. Disque VMDK dynamique de 10 Go sur un contrôleur SATA (AHCI).
3. Carte 1 en NAT, type Intel PRO/1000 MT Desktop (82540EM) : dans pfSense elle s'appelle `em0`, comme sous VMware.
4. Démarrer sur l'ISO pfSense CE 2.9.0 (Netgate Installer). Dans l'installeur : interface WAN `em0` en DHCP (l'installeur télécharge pfSense sur Internet), édition CE, système de fichiers UFS, schéma GPT en démarrage BIOS, disque entier.
5. À la fin de l'installation, choisir d'ouvrir un **shell** au lieu de redémarrer.

### C. Déposer la configuration du projet

Le shell de l'installeur est en clavier QWERTY : `/` = Maj+!, `:` = Maj+M, `.` = Maj+;, `-` = touche `)`. Il tourne sur le CD : il faut monter le disque installé. Remplacer `<IP du PC>` par l'adresse notée à l'étape A.

```
dhclient em0
gpart show ada0
mount /dev/ada0p2 /mnt
ls /mnt/cf/conf
fetch -o /tmp/pi.sh http://<IP du PC>:8000/post-install.sh
sh /tmp/pi.sh http://<IP du PC>:8000
umount /mnt
poweroff
```

`gpart` sert à repérer la partition `freebsd-ufs` (en GPT : `ada0p2`) ; `ls` doit répondre sans erreur ; `sh` doit afficher « post-install pfSense : OK ». Ne pas utiliser 10.0.2.2 (adresse de l'hôte vue depuis le NAT) : VirtualBox 7 la bloque. **Ne plus démarrer la VM ensuite** (règle d'or n°1). Arrêter le serveur web du PC (`python` ou `python3 -m http.server`) avec `Ctrl+C`.

### D. Publier

Le disque à envoyer est `pfsense-build.vmdk`, dans le dossier `VirtualBox VMs\pfsense-build` (Windows : `%USERPROFILE%\VirtualBox VMs\pfsense-build\`, Linux : `~/VirtualBox VMs/pfsense-build/`) : suivre « Envoyer un disque au serveur et le publier » avec le modèle `pfsense` (sans `check-disk.sh`, réservé à Windows). Après la publication, sur le serveur :

```
cd ~/vmfactory
V=$(ls server/www/templates/pfsense | sort | tail -1); echo $V
grep '"agent"' server/www/templates/pfsense/$V/meta.json
rm -r server/www/pfbuild
```

La deuxième commande doit afficher `"agent": 2`. La dernière retire les fichiers du site. Enfin, supprimer la VM `pfsense-build` dans VirtualBox (avec ses fichiers).

### E. Bon à savoir

- `"agent": 2` vient de `agent = 2` dans `templates/pfsense/template.toml`. Il permet au lanceur d'ajouter un relais ou un serveur DHCP à un pfSense déjà créé, sans effacer les réglages faits à la main.
- La configuration de base (`templates/pfsense/config-base.xml`) contient déjà ce qu'exige pfSense 2.9 : un identifiant `tracker` sur chaque règle, le clavier AZERTY de la console, la vérification des mises à jour désactivée, pas d'assistant de premier démarrage.
- Le mot de passe `admin` de chaque pfSense est calculé par le lanceur ; l'image n'en contient aucun autre.
- Une nouvelle version de pfSense se teste avant d'être publiée aux élèves : si un test échoue, on supprime la nouvelle version (voir « Revenir en arrière ») et les élèves gardent la précédente.

## Ajouter un autre Linux (Linux Mint, AlmaLinux, Ubuntu…)

Résultat attendu : un nouveau modèle dans le lanceur, pour n'importe quel Linux, **sans écrire de code**. Le modèle AlmaLinux 10 (`almalinux`, famille `redhat`) a été ajouté ainsi le 02/12/2026, et Linux Mint 22.3 testé de la même façon : leur fiche sert d'exemple (`templates/almalinux/template.toml`). Même principe que Windows : on installe le système à la main dans une VM maîtresse, on lance `preparer.sh` sur un clone, on publie le disque. Une nouvelle version d'un système déjà présent (Debian 14, AlmaLinux 11…) suit la même procédure, avec un nouvel identifiant de modèle.

### A. Créer la VM maîtresse dans VirtualBox

1. Nouvelle VM `MODELE-<système>`, ISO du système, cocher **Skip Unattended Installation**.
2. 2 processeurs, 4096 Mo de mémoire, disque **VMDK dynamique** (un seul fichier, sans instantané), 20 Go pour un serveur, 30 Go avec un bureau.
3. Système : **EFI décoché**. Stockage : disque sur le contrôleur **SATA (AHCI)** ; l'ISO peut rester sur le contrôleur IDE. Réseau : NAT, Intel PRO/1000 MT Desktop.

### B. Installer le système

- Langue et clavier français, fuseau Europe/Paris.
- Partitionnement : **pas de LVM, pas de chiffrement**, une seule partition `/` placée **en dernier** (plus, si l'installateur la demande, une petite partition `biosboot` de 1 Mo avant elle). Sous AlmaLinux, Rocky ou Fedora, LVM est le choix par défaut : partitionnement **personnalisé**, « Partition standard ».
- Compte : **`labo` / `P@ssw0rd`**, administrateur ; root verrouillé ; pas d'ouverture de session automatique.
- Le réseau doit être géré par **NetworkManager** (cas de toutes les distributions courantes).

### C. Mettre à jour et installer les outils

| Famille | Commandes (terminal de la VM) |
| --- | --- |
| Ubuntu, Linux Mint, Debian | `sudo apt update && sudo apt full-upgrade -y`, puis `sudo apt install -y openssh-server open-vm-tools virtualbox-guest-utils cloud-guest-utils` (avec bureau : ajouter `open-vm-tools-desktop virtualbox-guest-x11`) |
| AlmaLinux, Rocky, Fedora | `sudo dnf -y upgrade`, redémarrer, puis `sudo dnf -y install open-vm-tools cloud-utils-growpart tar bzip2 gcc make perl elfutils-libelf-devel kernel-devel-$(uname -r) kernel-headers` ; Guest Additions : menu Périphériques → Insérer l'image CD des Additions invité, puis `sudo mount /dev/cdrom /mnt && sudo /mnt/VBoxLinuxAdditions.run --nox11 && sudo umount /mnt` |

Redémarrer, retirer les CD (Périphériques → Lecteurs optiques), éteindre. La VM maîtresse n'est plus modifiée : la suite se fait sur un clone.

### D. Préparer un clone

1. Fabriquer le CD d'outils (« Le CD d'outils », plus haut) et le récupérer sur le PC.
2. VirtualBox : clic droit sur la VM maîtresse → **Cloner** → nom `<système>-a-publier`, **clone intégral**, « Générer de nouvelles adresses MAC ».
3. Insérer `model-tools.iso` dans le lecteur optique du clone, démarrer, se connecter en `labo`.
4. Monter le CD si le bureau ne l'ouvre pas seul : `sudo mkdir -p /mnt/outils && sudo mount /dev/sr0 /mnt/outils`. Puis, dans le dossier du CD (`/mnt/outils`, ou `/media/labo/MODELTOOLS` quand le bureau l'a ouvert) :

```
sudo bash /mnt/outils/preparer.sh --verifier
sudo bash /mnt/outils/preparer.sh
```

`--verifier` contrôle tout sans rien modifier : démarrage BIOS, partition `/` en dernier et sans LVM, compte `labo`, NetworkManager, `growpart`, outils invités VirtualBox et VMware, SSH. Chaque ligne `[ÉCHEC]` dit quoi corriger, **dans la VM maîtresse**, avant de refaire un clone. Sans option, le script installe l'agent VM Factory et, sur un système à SELinux (AlmaLinux), autorise les outils invités VirtualBox à lancer les logiciels de la partie 4 (module `vmf-vboxservice`) ; il fait passer les dépôts AlmaLinux par le dépôt principal en https (le réseau de l'établissement intercepte les miroirs en http) et désactive `mcelog` (sans objet dans une VM). Il efface ensuite l'identité de la machine (clés SSH, identifiant, profils réseau, journaux, historique), remplit l'espace libre de zéros (image plus petite), **affiche les valeurs à reporter dans la fiche du modèle** (famille, taille du disque, types de système pour VirtualBox et VMware), puis éteint la VM. Ne plus démarrer ce clone : il se configurerait comme une VM d'élève.

### E. Créer la fiche du modèle (serveur)

```
cd ~/vmfactory
./tools/vmfactory new-template <id> --manuel
nano templates/<id>/template.toml
```

`<id>` : minuscules, chiffres et tirets (par exemple `linux-mint`, `almalinux`). Remplir le nom et la description affichés aux élèves, la **famille** et le matériel affichés par `preparer.sh`, et `kind = "server"` ou `"client"` si besoin (fonctionnalités proposées). `builder = "manuel"` indique que le modèle n'a pas de fabrication automatique.

### F. Publier

Comme pour Windows : « Envoyer un disque au serveur et le publier », ci-dessous, avec `<modèle>` = l'identifiant choisi et le disque du clone (`~/VirtualBox VMs/<système>-a-publier/<système>-a-publier.vmdk`). `check-disk.sh` ne concerne que Windows : passer directement à `./tools/vmfactory publish <id> --disk ~/<id>.vmdk`.

### G. Tester

Dans le lanceur (F5) : créer une VM du nouveau modèle derrière pfSense, puis vérifier le nom (`hostname`), l'adresse IP fixe (`ip -br addr`), la connexion en `labo` / `P@ssw0rd`, `sudo`, l'agrandissement du disque (Ressources, puis `df -h /`), et le journal `/var/log/lab-init.log`. Sous VMware : même test.

### Logiciels et fonctionnalités sur ce modèle

Les logiciels de la partie 4 et les fonctionnalités (DHCP, DNS, jonction au domaine…) ne sont proposés que s'ils sont prévus pour la famille du modèle (clé `families` de leur fiche, voir chapitre 5 D). Les scripts fournis sont écrits pour Debian ; Cockpit, Ansible et les agents GLPI et Zabbix fonctionnent aussi sous AlmaLinux, et Kea, serveur et client FreeIPA sont propres à AlmaLinux (exemples de scripts `dnf` : `scripts/kea-dhcp/linux.sh`, `scripts/freeipa-server/linux.sh`). Pour en ouvrir un à Ubuntu ou Linux Mint : l'installer à la main sur une VM du modèle avec le lanceur après avoir ajouté `"ubuntu"` à `families`, vérifier qu'il fonctionne, puis augmenter sa `version`. Pour AlmaLinux (`dnf`, pare-feu firewalld, SELinux), il faut en général une branche `dnf` dans le script (modèle : `scripts/zabbix-agent/linux.sh`), puis ajouter `"redhat"` à `families`.

### Retirer un modèle

Sur le serveur, en remplaçant `<id>` :

```
cd ~/vmfactory
rm -rf templates/<id> server/www/templates/<id>
./tools/vmfactory catalog
git status
```

Le modèle disparaît du lanceur à l'actualisation suivante. Si la fiche avait été enregistrée dans git, `git status` montre sa suppression : l'enregistrer (`git add -A && git commit -m "Retrait du modèle <id>"`). Sur les PC, les VM déjà créées ne sont pas touchées ; l'image téléchargée disparaît au ménage automatique du lanceur (ou bouton poubelle de la zone des images).

## Envoyer un disque au serveur et le publier

Pour Windows 11, Windows Server 2025 et pfSense. Remplacer `<modèle>` par `win-11`, `win-server-2025` ou `pfsense`, et le chemin du disque par celui du clone (Windows) ou de `pfsense-build`. Dans les commandes Windows, `win-11.vmdk` sert d'exemple de nom de fichier.

### 1. Compresser le disque (PC)

Le disque compressé est deux à trois fois plus petit : 34 Go deviennent environ 19 Go pour Windows Server.

**Windows (PowerShell).**

```
& "C:\Program Files\qemu\qemu-img.exe" convert -p -O vmdk -o subformat=streamOptimized "$env:USERPROFILE\VirtualBox VMs\win11-a-publier\win11-a-publier.vmdk" "$env:USERPROFILE\win-11.vmdk"
(Get-Item "$env:USERPROFILE\win-11.vmdk").Length
```

Le chemin `C:\Program Files\qemu\` est celui de l'installation par défaut de QEMU. La seconde commande affiche la taille en octets : la noter.

**Linux.**

```
qemu-img convert -p -O vmdk -o subformat=streamOptimized "$HOME/VirtualBox VMs/win11-a-publier/win11-a-publier.vmdk" ~/<modèle>.vmdk
ls -l ~/<modèle>.vmdk
```

Noter le nombre d'octets affiché par `ls -l`.

### 2. Envoyer le disque (PC, VPN actif)

Dans les deux cas, vérifier d'abord que le serveur répond et a assez de place :

```
ssh labo@192.0.2.10 'hostname; df -h /'
```

La commande doit répondre `srv-vmfactory`, avec assez de place. Compter 40 minutes à 1 heure pour un Windows (5 à 6 Mo/s par le VPN). Garder le PC éveillé pendant l'envoi (désactiver la mise en veille).

**Windows : WinSCP.**

1. Ouvrir WinSCP : protocole **SFTP**, nom d'hôte `192.0.2.10`, port 22, utilisateur `labo`, puis Connexion.
2. Dans le panneau de gauche, aller dans le dossier de l'utilisateur ; dans celui de droite, rester dans `/home/labo/`.
3. Glisser `win-11.vmdk` (ou le fichier du modèle voulu) du panneau de gauche vers celui de droite.
4. Si la connexion coupe, rouvrir WinSCP et refaire le même glisser-déposer : WinSCP détecte le fichier partiel (extension `.filepart`) et propose de **reprendre**. La reprise ne marche qu'en SFTP.

Sans WinSCP, la commande `scp "$env:USERPROFILE\win-11.vmdk" labo@192.0.2.10:/home/labo/` fait le même envoi, mais elle ne sait pas reprendre : après une coupure, tout recommence.

**Linux.**

```
rsync -h --progress --partial --inplace ~/<modèle>.vmdk labo@192.0.2.10:/home/labo/<modèle>.vmdk
```

Si l'envoi est coupé, relancer exactement la même commande : il reprend où il s'était arrêté.

### 3. Comparer les tailles

Le nom du fichier sur le serveur doit être celui attendu par la suite (`~/<modèle>.vmdk`). Sous Windows, si le fichier s'appelle `win-11.vmdk`, le modèle est `win-11` : le nom colle. Pour `win-server-2025` ou `pfsense`, nommer le fichier en conséquence avant l'envoi. Depuis PowerShell ou le terminal Linux :

```
ssh labo@192.0.2.10 'ls -l /home/labo/<modèle>.vmdk'
```

Le nombre d'octets doit être identique à celui de l'étape 1. Sinon, relancer l'étape 2. Pour une vérification complète, comparer aussi les empreintes SHA-256 (quelques minutes pour un gros disque) :

```
Get-FileHash -Algorithm SHA256 "$env:USERPROFILE\win-11.vmdk"
ssh labo@192.0.2.10 'sha256sum /home/labo/<modèle>.vmdk'
```

La première commande est pour Windows, la seconde est valable partout. Sous Linux, remplacer la première par `sha256sum ~/<modèle>.vmdk`. Les deux empreintes doivent être identiques.

### 4. Vérifier et publier (serveur)

```
ssh labo@192.0.2.10
tmux attach -t build 2>/dev/null || tmux new -s build
cd ~/vmfactory
sudo bash tools/check-disk.sh ~/<modèle>.vmdk
./tools/vmfactory publish <modèle> --disk ~/<modèle>.vmdk
V=$(ls server/www/templates/<modèle> | sort | tail -1); echo $V
grep -E '"user"|"password"|"name"' server/www/templates/<modèle>/$V/meta.json
```

`check-disk.sh` (Windows seulement) doit afficher « disque prêt à être publié ». Il ouvre le disque en lecture seule et contrôle : sysprep présent, agent LabInit installé et à jour, tâche planifiée LabInit, journal de PREPARER. `publish` recopie le disque en `disk.vmdk` compressé (lisible par VirtualBox et VMware, sous Windows comme sous Linux), écrit le `meta.json` et met à jour le catalogue : les lanceurs voient la nouvelle version immédiatement.

### 5. Nettoyer

Une fois la publication réussie : `rm ~/<modèle>.vmdk` sur le serveur, et supprimer la copie compressée sur le PC (Windows : `Remove-Item "$env:USERPROFILE\win-11.vmdk"` ; Linux : `rm ~/<modèle>.vmdk`). Garder la VM maîtresse (Windows) ; le clone publié peut être supprimé après les tests.

## Tester une image publiée

Une image n'est terminée que lorsqu'une VM créée depuis elle fonctionne. Actualiser la page du lanceur (touche F5) pour qu'il lise le nouveau catalogue, puis créer les VM suivantes. Noter le résultat dans le tableau de suivi de `docs/IMAGES-FINALES.md`.

### Tests communs

| Test | Résultat attendu |
| --- | --- |
| Créer la VM avec le lanceur | Elle démarre, se configure seule, la fenêtre s'ouvre à la fin |
| Connexion | Compte du modèle (pfSense : `admin` et mot de passe choisi) |
| Nom et réseau | Le nom et l'adresse prévus (IP fixe, ou adresse du serveur DHCP) |
| Arrêter (lanceur) | La VM s'éteint seule (Windows : en moins de 2 minutes) |
| Ressources : +1 processeur, +1 Go, +10 Go de disque, puis démarrer | Valeurs appliquées ; disque agrandi automatiquement |

### Tests par image

| Image | Scénario | Vérifications |
| --- | --- | --- |
| pfSense | Création avec serveur DHCP (onglet), puis avec relais ; relais changé en serveur DHCP VM allumée | Internet depuis une VM, DNS de sortie, console en AZERTY, interface web `https://10.10.10.1` depuis `lan_server` |
| Windows Server | AD + DNS + DHCP (plage de `lan_client`) + web, sur `lan_server` | `Get-ADDomain` = `labo.internal` ; `Get-DhcpServerInDC` ; étendue active ; page IIS ; `C:\ProgramData\LabInit\lab-init.log` lisible |
| Windows 11 | `lan_client` en DHCP + « Joindre un domaine » (`Administrateur`, contrôleur `10.10.10.10`) | `ipconfig /all` ; `nltest /sc_verify:labo.internal` = Success ; connexion `LABO\Administrateur` ; `Get-Service VBoxService` = Running ; `extend-c.log` après agrandissement |
| Debian CLI | IP fixe sur `lan_server`, puis DHCP + jonction au domaine | `sudo -s` et `su -` demandent un mot de passe ; `realm list` ; `id administrateur` ; `grep agrandie /var/log/lab-init.log` ; partie 4 : installer Nginx dans la VM allumée (vérifie les outils invités) |
| Debian GUI | `lan_client` en DHCP + jonction au domaine | Écran qui suit la fenêtre (menu Écran → ajuster automatiquement), presse-papiers bidirectionnel, `lsmod \| grep vbox`, écran de connexion avec champ de saisie, `sudo -l` pour `administrateur` |

Faire les mêmes tests **sous VMware Workstation** : à la place des Guest Additions, ce sont les VMware Tools (Windows) et open-vm-tools (Debian) qui travaillent. Sous VMware, pour ajouter un relais ou un serveur DHCP à un pfSense existant, il faut d'abord l'éteindre : la modification s'applique au démarrage suivant.

### Comportements normaux (pas des pannes)

- Première connexion d'un compte du domaine sur Windows 11 : écran « Bienvenue » pendant 2 à 5 minutes (création du profil). Les suivantes sont rapides.
- Pendant la création d'une Debian GUI, la session `labo` s'ouvre seule puis, si la VM rejoint le domaine, revient à l'écran de connexion.
- Sur une VM Windows, le pilote d'affichage des Guest Additions n'est actif qu'après le premier redémarrage qui suit leur installation.

## Revenir en arrière, faire le ménage, enregistrer

### Revenir à la version précédente d'une image

Le catalogue sert toujours la version la plus récente d'un modèle. Pour retirer une version défectueuse (sur le serveur) :

```
cd ~/vmfactory
ls server/www/templates/<modèle>
rm -r server/www/templates/<modèle>/<version défectueuse>
./tools/vmfactory catalog
./tools/vmfactory list
```

`ls` liste les versions, la plus récente en dernier ; après `list`, la version précédente est de nouveau servie.

### Faire le ménage

Une fois une nouvelle version validée, ne garder que les deux dernières de chaque modèle (la nouvelle, et la précédente pour pouvoir revenir en arrière) :

```
./tools/vmfactory prune --keep 2
./tools/vmfactory list
df -h /
```

Supprimer aussi les fabrications Debian intermédiaires, devenues inutiles : `rm -r ~/vmfactory/work/debian-cli/* ~/vmfactory/work/debian-gui/*`.

### Enregistrer dans git

Toute modification du dépôt (un `template.toml`, `provision.sh`, le tableau de suivi…) est enregistrée sur le serveur :

```
cd ~/vmfactory
./tools/verifier.sh
git status
git add -A
git commit -m "Windows 11 : image du 12/01/2027 (mises à jour de janvier)"
git log --oneline -3
```

- Toute modification des fichiers Windows (`builders/windows`, `templates/win-*`, `agents/windows`, `features/*/windows.ps1`) est aussi décrite dans `CHANGES-WINDOWS.md`.
- Les images elles-mêmes ne vont pas dans git (trop volumineuses) : seul le tableau de suivi de `docs/IMAGES-FINALES.md` garde la trace des versions.
- Sauvegarde : copier `server/www/templates/` (les images) et `config/vmfactory.toml` sur le stockage partagé de l'établissement après chaque publication validée.

## Chapitre 5 : Ajouter des logiciels aux VM (partie 4 du lanceur)

La partie « 4. Ajouter des logiciels » du lanceur permet à un élève d'installer un logiciel dans une VM déjà créée, **allumée jusqu'au bout**. Les logiciels proposés sont des **scripts** que l'enseignant publie dans le dossier `scripts/` du serveur : ajouter un logiciel ne demande ni refabriquer une image ni recompiler le lanceur.

### A. Comment ça marche

Le lanceur télécharge le script (une copie reste sur le PC de l'élève), le copie dans la VM grâce aux outils invités de l'hyperviseur (VirtualBox : Guest Additions ; VMware : VMware Tools ou open-vm-tools), le lance en administrateur, affiche le journal, puis retient la version du script installée dans cette VM.

| Système de la VM | Compte utilisé pour lancer le script | Journal dans la VM |
| --- | --- | --- |
| Linux | Compte de la VM (`labo` par défaut) avec `sudo`, ou directement `root` | `/var/log/vmfactory/<script>.log` |
| Windows | Compte `Administrateur` intégré (seul compte dont les commandes lancées ainsi ont les droits complets) | `C:\ProgramData\VMFactory\logs\<script>.log` |

Ne sont pas concernés : pfSense, les VM éteintes et les VM sans outils invités.

### B. Scripts fournis

| Logiciel (nom affiché) | Système | Contenu |
| --- | --- | --- |
| Serveur web Nginx | Linux | Nginx et une page d'accueil (nom, adresse). Incompatible avec Apache et GLPI |
| Serveur web Apache | Linux | Apache, PHP et une page d'accueil. Incompatible avec Nginx |
| GLPI (gestion de parc et assistance) | Linux | GLPI (dernière version officielle, ou celle saisie) avec MariaDB, installé sur le serveur web déjà présent (Nginx via PHP-FPM, ou Apache), sinon Apache. GLPI devient le site principal de la VM (`http://<adresse>/`). Prévoir 5 à 10 minutes et au moins 1,5 Go libres. Compte administrateur par défaut `labo` (mot de passe par défaut du lanceur). |
| Agent GLPI (inventaire) | Linux (Debian, AlmaLinux) et Windows | Installe l'agent GLPI officiel, qui envoie l'inventaire de la machine au serveur GLPI dont on saisit l'adresse (par exemple `http://10.10.10.252/`) |
| Docker | Linux | Installe Docker. Le compte de la VM est ajouté au groupe `docker` : il faut se reconnecter à la VM pour utiliser `docker` sans `sudo` |
| Serveur FTP (vsftpd) | Linux | Serveur FTP vsftpd |
| MariaDB + phpMyAdmin | Linux | Serveur de bases de données MariaDB et son interface web phpMyAdmin. Compte administrateur par défaut `labo` (mot de passe par défaut du lanceur). |
| Partage de fichiers Samba | Linux | Partage de fichiers compatible Windows (Samba) |
| WordPress | Linux | Site WordPress. Compte administrateur par défaut `labo` (mot de passe par défaut du lanceur). |
| Zabbix (serveur de supervision) | Linux | Serveur de supervision Zabbix. Compte administrateur par défaut `labo` (mot de passe par défaut du lanceur). |
| Agent Zabbix | Linux (Debian, AlmaLinux) et Windows | Agent Zabbix 2 relié au serveur indiqué (sous Windows : installeur officiel ; AlmaLinux et Windows : port 10050 ouvert) |
| Cockpit (administration web) | Linux (Debian, AlmaLinux) | Administration de la VM dans un navigateur, `https://<adresse>:9090`, compte de la VM |
| Ansible (machine de contrôle) | Linux (Debian, AlmaLinux) | ansible-core, clé SSH du compte, dossier `~/ansible` (inventaire `[lab]`, `ansible.cfg`, `ping.yml`) |
| Serveur DHCP Kea | AlmaLinux | Serveur DHCP Kea (réseau de la VM, ou autre réseau par le relais DHCP de pfSense). Un seul serveur DHCP par réseau : couper celui de pfSense |
| Serveur FreeIPA (annuaire) | AlmaLinux | Domaine FreeIPA `ipa.labo.internal` par défaut, DNS intégré, compte `admin` (mot de passe par défaut du lanceur). 4 Go de mémoire, 10 à 20 min. Ne plus renommer la VM ni changer son adresse ensuite |
| Client FreeIPA | AlmaLinux | Inscription au domaine FreeIPA (adresse et nom complet du serveur), dossier personnel créé à la première connexion |
| Outils d'administration (PuTTY, WinSCP, Notepad++, 7-Zip, Wireshark) | Windows | Installés avec le gestionnaire de paquets Chocolatey (accès à Internet nécessaire). Pour capturer avec Wireshark, Npcap est à installer à la main depuis npcap.com |
| Clients Telnet et TFTP | Windows | Active les clients Telnet et TFTP (Windows Server et Windows 11) |

Sur une VM Windows de VM Factory, la recherche Windows est désactivée : les outils se retrouvent dans « Toutes les applications » du menu Démarrer, pas par la recherche. Les scripts qui se connectent à un autre serveur (agents GLPI et Zabbix) demandent son adresse dans le formulaire.

Détails de GLPI : configuration dans `/etc/glpi`, données dans `/var/lib/glpi`, journaux dans `/var/log/glpi`. Le compte administrateur de GLPI est celui saisi par l'élève (vide = `labo`, avec le mot de passe par défaut du lanceur ; le compte `glpi` est alors désactivé). Il n'est appliqué qu'à la **première** installation : une mise à jour ne touche pas aux mots de passe. Les comptes de démonstration de GLPI sont conservés. Le mot de passe interne de la base MariaDB n'est jamais utilisé pour se connecter.

### C. Ajouter un logiciel

Sur le serveur (`ssh labo@192.0.2.10`, VPN actif), dans tmux ou non (c'est rapide). Exemple avec un logiciel fictif :

```
cd ~/vmfactory
./tools/vmfactory new-script mon-logiciel --name "Mon logiciel" --os linux
```

`--os` vaut `linux`, `windows` ou `both`. La commande crée le dossier `scripts/mon-logiciel/` avec un `script.toml` (la fiche du logiciel) et un fichier de script prérempli (`linux.sh` ou `windows.ps1`). Les modifier avec nano :

```
nano scripts/mon-logiciel/script.toml
nano scripts/mon-logiciel/linux.sh
```

Dans nano : `Ctrl+O` puis `Entrée` pour enregistrer, `Ctrl+X` pour quitter. Pour un script Windows, modifier `windows.ps1` de la même façon directement sur le serveur : le fichier doit rester en UTF-8 avec BOM, ce que `new-script` fait à la création (ne pas le recopier depuis le Bloc-notes). Vérifier le projet, puis publier et enregistrer :

```
./tools/verifier.sh
./tools/vmfactory catalog
git add scripts/mon-logiciel && git commit -m "Script : mon logiciel"
```

`verifier.sh` ne modifie rien : il contrôle la syntaxe des scripts, relit toutes les fiches (`script.toml`, `feature.toml`, `template.toml`) et vérifie le lanceur. Il doit finir par « RÉSULTAT : tout est bon » ; une ligne `[ÉCHEC]` indique le fichier et l'erreur à corriger. Les scripts Windows (`.ps1`) ne sont contrôlés que si PowerShell (`pwsh`) est installé sur le serveur : sinon, les tester sur une VM (F).

`catalog` publie le logiciel : il apparaît dans les lanceurs à leur prochaine actualisation (F5), sans recompiler le lanceur. Pour retirer un logiciel : supprimer son dossier dans `scripts/`, puis relancer `./tools/vmfactory catalog`.

### D. La fiche `script.toml`

| Clé | Rôle |
| --- | --- |
| `name`, `description` (et `name_en`, `description_en`) | Nom et texte affichés dans le lanceur, en français et en anglais |
| `version` | Numéro du script. **À augmenter à chaque modification** : les VM qui ont l'ancienne version affichent alors « Mise à jour disponible » |
| `duration` | Durée indiquée à l'élève (par exemple « 5 à 10 min ») |
| `conflicts` | Scripts ou fonctionnalités incompatibles sur la même VM (par exemple `["nginx", "web-server"]`) : le logiciel est grisé avec « Incompatible avec … » |
| `required = true` (dans un `[[param]]`) | Champ obligatoire : marqué * dans le lanceur, l'installation refuse de démarrer s'il est vide |
| `message` (et `message_en`) | Message affiché à la fin ; `{ip}` = adresse de la VM, `{clé}` = valeur d'un paramètre |
| `[[param]]` | Un paramètre demandé à l'élève : `key`, `label`, `label_en`, `default`. Le script reçoit la valeur dans la variable `VMF_P_<CLÉ EN MAJUSCULES>` |
| `families` | Familles Linux pour lesquelles `linux.sh` est écrit, par exemple `["debian", "ubuntu"]`. Absent = Debian seulement. Sur un autre Linux (AlmaLinux…), le logiciel n'est pas proposé. Même clé dans `feature.toml` pour les fonctionnalités |

La documentation complète est dans `docs/SCRIPTS.md`, sur le serveur.

### E. Règles d'écriture d'un script

- **Relançable sans risque.** Une mise à jour est le même script relancé sur une VM où il a déjà tourné : ne jamais effacer les données de l'élève.
- **Un échec = un code de sortie non nul.** Linux : `set -euo pipefail` en début de script. Windows : `$ErrorActionPreference = 'Stop'`.
- **Linux :** bash exécuté en root, `DEBIAN_FRONTEND=noninteractive` déjà positionné, aucune saisie possible. Pour les gros fichiers, ne pas travailler dans `/tmp` (en mémoire sur Debian 13) : utiliser `/var/tmp`.
- **Windows :** Windows PowerShell 5.1 en administrateur, pas de bloc `param()` (les paramètres sont dans `$env:VMF_P_<CLÉ>`), fichier en UTF-8 avec BOM.
- **Terminer par une vérification** (par exemple un `curl` sur le service) et un message clair.
- **Pièges de scripts.** Avec `set -o pipefail`, ne jamais écrire `x=$(ls a b | head -1)` : un fichier absent arrête le script sans message ; utiliser une boucle avec `[ -f ]`. En PowerShell, tester une liste vide avec `.Count -eq 0` (un tableau qui ne contient que 0 est considéré comme faux).

### F. Tester un script

1. Sur une VM de test **allumée** (Debian CLI ou GUI refabriquée, ou Windows), ouvrir le lanceur, partie 4, choisir la VM et le logiciel, puis « Installer ».
2. Lire le journal affiché, puis vérifier le service (adresse indiquée à la fin).
3. Augmenter la `version` dans `script.toml`, relancer `./tools/vmfactory catalog`, actualiser le lanceur : la VM doit afficher « Mise à jour disponible » et le bouton « Mettre à jour ».

## Chapitre 6 : Mettre à jour le serveur et le lanceur

Quand le projet évolue (nouveau lanceur, nouveau script, modification des fonctionnalités ou de la configuration), la nouvelle version est livrée sous forme d'un fichier `vmfactory.zip`, à déposer sur le serveur.

### A. Déposer la nouvelle version

Envoyer le fichier depuis le PC (VPN actif) :

**Windows (PowerShell).**

```
scp "$env:USERPROFILE\Downloads\vmfactory.zip" labo@192.0.2.10:~
```

**Linux.**

```
scp ~/Téléchargements/vmfactory.zip labo@192.0.2.10:~
```

### B. Installer et publier (serveur)

Dans tmux (le script pose une question et peut recompiler le lanceur, ce qui prend quelques minutes) :

```
ssh labo@192.0.2.10
cd ~/vmfactory
git status
./tools/deploy.sh ~/vmfactory.zip
```

- `git status` doit indiquer qu'il n'y a rien à enregistrer (« nothing to commit » ou « rien à valider ») ; sinon, le script refuse de démarrer. Enregistrer d'abord les modifications en cours (`git add -A && git commit -m "…"`) ou les annuler (`git reset --hard`).
- Le script vérifie la nouvelle version avec `verifier.sh` **avant** de toucher au serveur : en cas d'erreur, rien n'est modifié.
- Il affiche ensuite les fichiers ajoutés, modifiés et **supprimés**, et demande confirmation. Relire la liste « Supprimés » avant de répondre `o` : un fichier qu'on ne s'attend pas à voir disparaître → répondre `N` et vérifier d'abord.
- Il recompile le lanceur **seulement** si son code a changé (« Version du lanceur : AAAAMMJJ.HHMM », heure de Paris), puis régénère le catalogue. Il ne touche jamais aux images publiées, aux ISO, aux certificats ni à `config/vmfactory.toml`.

Enregistrer la livraison dans git, puis supprimer le zip :

```
git commit -m "Mise à jour du projet : résumé de ce qui change"
rm ~/vmfactory.zip
```

Pour annuler une livraison avant ce commit : `git reset --hard`, puis `./tools/vmfactory catalog` (et `./tools/build-launcher.sh` si le lanceur venait d'être recompilé). Après le commit : voir `docs/MAINTENANCE.md`, « Annuler une livraison ».

Ne plus utiliser `unzip -o` sur le serveur : il ne supprime jamais les fichiers retirés du projet, qui s'accumulent alors sans que personne ne le voie.

> **Commandes longues (build, publish).** Toujours dans tmux, une commande par bloc, rien d'enchaîné derrière. Après un `publish`, vérifier que le sha256 du `meta.json` est celui du `disk.vmdk` (`sha256sum`).

Ensuite, les lanceurs ouverts chez les élèves affichent un bandeau orange « nouvelle version disponible » avec le lien de téléchargement. Le serveur interdit la mise en cache des lanceurs : il n'y a rien à actualiser sur le site.

### C. Configuration du serveur web Apache

Le modèle de la configuration est `server/apache/vmfactory.conf` ; le site en service est `/etc/apache2/sites-available/vmfactory.conf`. Elle interdit la mise en cache du lanceur (`/launcher/`), des scripts (`/scripts/`) et de la page d'accueil. Après une modification du site en service :

```
sudo apache2ctl configtest
sudo systemctl reload apache2
```

`configtest` doit répondre « Syntax OK » avant le rechargement.

### D. Refabriquer une Debian après une modification

Après une modification de `builders/debian/provision.sh`, refabriquer et republier la ou les Debian concernées (chapitre 3, B et C), dans tmux.

## Maintenance courante

Le fonctionnement courant de VM Factory ne demande que deux types de mises à jour : les images (chapitres 1 à 4) et les scripts de la partie 4 (chapitre 5). Faire évoluer le lanceur reste possible (chapitre 6), mais n'est pas nécessaire pour l'utiliser.

### Calendrier

| Quand | Quoi | Où |
| --- | --- | --- |
| Chaque rentrée et en février (tous les 6 mois) | Refaire les images Windows 11 et Windows Server 2025 (correctifs de sécurité). Les ISO Windows sont des versions d'évaluation, valables 180 jours après l'installation : republier l'image avant l'échéance (une image refaite repart pour 180 jours), et vérifier la date avant chaque période de TP | Chapitres 1 et 2, « Tester une image publiée » |
| Chaque rentrée | Refaire les images Debian CLI et GUI (correctifs de sécurité), 15 à 30 minutes chacune, dans tmux | Chapitre 3 |
| Chaque rentrée | Refaire l'image AlmaLinux : démarrer la VM maîtresse `MODELE-alma`, `sudo dnf -y upgrade`, éteindre, nouveau clone, `preparer.sh`, publier | « Ajouter un autre Linux », D à G |
| Chaque rentrée | Installer chaque logiciel de la partie 4 sur une VM neuve ; corriger un script dont le dépôt ou la procédure a changé, puis augmenter sa version | Chapitre 5, E et F |
| Nouvelle version de Debian (tous les 2 ans environ) | Vérifier `base_url` et l'ISO dans `templates/debian-*/template.toml`, refaire les deux images, retester tous les scripts Linux | Chapitres 3 et 5 |
| Nouvelle version de pfSense | Refaire l'image pfSense | Chapitre 4 |
| Nouvelle version majeure de VirtualBox ou VMware | Avant de l'installer en salle : créer une VM, la démarrer, l'arrêter, installer un logiciel. Versions validées : VirtualBox 7.2, VMware Workstation 17 | « Tester une image publiée » |
| Après chaque publication | `./tools/vmfactory prune --keep 2`, enregistrement dans git, sauvegarde | « Revenir en arrière, faire le ménage, enregistrer » |

### Préparer une séance de TP

Retours de la première séance (26/11/2026) :

- **Téléchargement :** la durée dépend du réseau de l'établissement et du nombre d'élèves qui téléchargent en même temps (les images sont déjà compressées). Le plus efficace est que les images soient **déjà sur les PC** avant la séance : faire lancer une création (ou télécharger les images) la veille, ou copier le dossier des images d'un PC à l'autre (guide étudiant, « Partager une image avec un camarade »). Un élève qui s'est trompé d'image peut arrêter le téléchargement avec le bouton **Annuler le téléchargement**.
- **Configuration :** sur les PC qui ont peu de mémoire (8 Go), la configuration des VM peut être **3 à 4 fois plus longue**, car Windows (4 Go par VM par défaut) oblige le PC à utiliser son disque comme mémoire. Conseiller une machine Windows à la fois, 2 Go pour Windows Server, et d'éteindre les VM inutiles. Un PC avec SSD est nettement plus rapide qu'avec un disque dur.
- **Active Directory :** le nom de la VM et le nom NetBIOS du domaine doivent être différents (`DomaineA` + `domaineA.local` est refusé par Windows). Le lanceur refuse maintenant cette combinaison avant la création.

### Ce que le lanceur ne fait pas, et comment faire

- **Garder une VM :** les élèves l'exportent en `.ova` depuis l'hyperviseur (VirtualBox : Fichier, Exporter un appareil virtuel ; VMware : Fichier, Exporter vers OVF). La procédure est dans le guide étudiant.
- **Renommer une VM :** la renommer dans l'hyperviseur (le lanceur la retrouve par son identifiant ; le nom ne change ni dans le lanceur ni dans le système de la VM), ou la supprimer puis la recréer.
- **VM adoptée par erreur :** bouton **Ne plus gérer**, qui la retire du lanceur sans la modifier.

> **Reprendre le projet.** Les gestes de maintenance (vérifier, installer une nouvelle version, modifier un fichier, annuler une livraison, tâches périodiques) sont résumés dans `docs/MAINTENANCE.md`. Le fonctionnement du code est expliqué dans `docs/ARCHITECTURE.md`. Les donner en premier à toute personne ou IA qui reprend la maintenance.

## Dépannage

Problèmes réellement rencontrés pendant la fabrication et la publication des images.

### Windows

| Symptôme | Cause | Solution |
| --- | --- | --- |
| Sysprep échoue avec 0x800F0975 | `Dism /ResetBase` lancé sur Windows 11 | Repartir de la VM maîtresse (nouveau clone), sans ResetBase |
| Sysprep échoue sur Windows 11, sans ResetBase | Application du Store installée pour un seul utilisateur | `Get-AppxPackage -AllUsers <nom> \| Remove-AppxPackage -AllUsers`, puis relancer PREPARER.cmd |
| La VM ne s'éteint pas après PREPARER.cmd | Échec d'une étape ou de sysprep | Lire le message, puis `C:\Windows\Temp\prepare-model.log` et `C:\Windows\System32\Sysprep\Panther\setupact.log` |
| PREPARER refuse : « une partition se trouve après C: » | Partition Recovery présente | Chapitre 1, étape D |
| PREPARER refuse : « code 2 absent » | CD d'outils fabriqué avec un dépôt ancien | `git pull`, refaire le CD, relancer PREPARER |
| `check-disk.sh` affiche [ABSENT] | PREPARER pas lancé, ou ancien agent | Ne pas publier ; refaire un clone et PREPARER avec un CD à jour |
| « Press any key to boot » | Comportement normal du DVD Windows | Appuyer sur une touche dans la VM |
| Windows 11 refuse l'installation | VM sans TPM | Les trois commandes `reg add` de Maj + F10 (chapitre 1, étape B) |
| Windows 11 exige un compte Microsoft | Choix par défaut de l'installeur | « Pour l'école », puis « Joindre un domaine à la place » |
| Pas de copier-coller dans la VM de fabrication | Outils invités volontairement absents | Taper les commandes à la main : elles sont courtes |

### Envoi et publication

| Symptôme | Cause | Solution |
| --- | --- | --- |
| L'envoi s'interrompt | Coupure du VPN ou mise en veille du PC | Linux : relancer la même commande `rsync`, il reprend. Windows : refaire le glisser-déposer dans WinSCP et choisir de reprendre (SFTP uniquement) |
| `ssh` ou `qemu-img` « n'est pas reconnu » (Windows) | Outil non installé, ou PowerShell ouvert avant l'installation | Refaire les installations (`winget`), fermer et rouvrir PowerShell ; pour `qemu-img`, utiliser le chemin complet `C:\Program Files\qemu\qemu-img.exe` |
| VirtualBox très lent sous Windows | Hyper-V, WSL2 ou « Intégrité de la mémoire » actifs | Les désactiver le temps de la fabrication, puis redémarrer le PC |
| L'envoi semble terminé mais le fichier du serveur est incomplet ou différent | Reprise après une coupure (rsync sans `--inplace`, ou fichier `.filepart` renommé trop tôt) | Supprimer le fichier du serveur, renvoyer, comparer les tailles et les empreintes |
| Le serveur ne répond pas en SSH | VPN inactif (le port 22 n'est ouvert que par le VPN) | Activer le VPN ; `ssh labo@192.0.2.10 hostname` doit répondre `srv-vmfactory` |
| Caractères parasites dans tmux | Console web de Proxmox | Se connecter en SSH depuis un PC |
| Le lanceur ne voit pas la nouvelle version | Page ouverte avant la publication | Actualiser la page (F5) ; le serveur interdit la mise en cache du catalogue |

### Debian

| Symptôme | Cause | Solution |
| --- | --- | --- |
| `build` très lent ou « ATTENTION : pas de KVM » | `/dev/kvm` absent sur le serveur | Demander à l'administrateur de la plateforme de virtualisation le type de processeur « host » pour `srv-vmfactory` ; ne pas utiliser `--tcg` (plusieurs heures) |
| `build` bloqué ou en échec | Installation Debian interrompue (miroir, réseau) | Relancer ; pour voir l'écran : `--gui` ; journal détaillé : `--debug` |
| Le `grep` des Guest Additions ne trouve rien | Téléchargement ou compilation échoués | Ne pas publier ; `tail -40 ~/build-debian-gui.log`, relancer la fabrication |
| Le `grep` des Guest Additions de la CLI ne trouve rien | Téléchargement ou compilation échoués | Ne pas publier ; `tail -40 ~/build-debian-cli.log`, relancer la fabrication |
| Installation de Packer : erreur de clé | `gpg` absent du serveur | Utiliser la clé `.asc` (chapitre 3, F) |

### pfSense

| Symptôme | Cause | Solution |
| --- | --- | --- |
| `fetch` : « No route to host » ou délai dépassé | Adresse 10.0.2.2 utilisée (bloquée par VirtualBox 7), ou pare-feu Windows qui bloque Python | Utiliser l'adresse IP réelle du PC ; sous Windows, autoriser Python dans le pare-feu (réseaux privés et publics) |
| Les caractères tapés ne correspondent pas | Shell de l'installeur en QWERTY | `/` = Maj+!, `:` = Maj+M, `.` = Maj+; |
| `ls /mnt/cf/conf` : fichier introuvable | Mauvaise partition montée | `gpart show ada0` : monter la partition `freebsd-ufs` (GPT : `ada0p2` ; MBR : `ada0s1a`) |
| `meta.json` sans `"agent": 2` | `agent = 2` absent du `template.toml` | Le remettre, supprimer la version publiée, republier |
| pfSense démarre avec l'assistant de configuration | `post-install.sh` non exécuté sur le disque installé | Refaire l'étape C du chapitre 4 sur une nouvelle installation |

### Partie 4 : installer un logiciel dans une VM

| Message dans le lanceur | Cause | Solution |
| --- | --- | --- |
| « les outils invités de la VM ne répondent pas » | VM pas encore démarrée jusqu'au bout, ou outils invités absents | Attendre le bureau ou l'invite de connexion. Debian CLI créée avant le 18/11 : recréer la VM avec la nouvelle image. VM adoptée : y installer les Guest Additions ou les VMware Tools |
| « compte ou mot de passe refusé » | Mauvais compte, ou compte `Administrateur` inactif (Windows 11 créé avant le 18/11) | Dans la VM, PowerShell administrateur : `net user Administrateur <mot de passe du lanceur> /active:yes` |
| « sudo a refusé le mot de passe » | Mauvais mot de passe du compte Linux | Saisir le bon mot de passe dans le formulaire |
| « … a échoué (code N) » | Erreur dans le script | Lire le journal affiché, ou celui de la VM (chapitre 5, A) |
| Logiciel grisé : « Incompatible avec … » | Un logiciel incompatible est déjà installé (même port 80, par exemple) | Normal : choisir une autre VM, ou refaire une VM |
| Le logiciel n'apparaît pas dans la liste | Script non publié, ou système de la VM non prévu | `./tools/vmfactory catalog` sur le serveur, actualiser le lanceur ; vérifier `--os` du script |
| « Impossible d'obtenir le verrou /var/lib/dpkg/lock-frontend » | La VM finissait ses mises à jour automatiques | Relancer ; les lanceurs du 18/11 et suivants attendent tout seuls |
| « Le site affiche 404 pour l'agent GLPI » ou machine absente de GLPI | Authentification des agents non choisie (GLPI 11+) | Script GLPI 1.6 ou plus : Mettre à jour ; sinon Administration > Inventaire > Authentification des agents : Aucun |

## Lexique et fichiers utiles

| Mot | Signification simple |
| --- | --- |
| Image | Fichier disque (.vmdk) qui sert de modèle pour créer des VM |
| Modèle (template) | Une sorte d'image (`win-11`, `debian-cli`…), décrite par son `template.toml` |
| Version | Une publication d'un modèle, nommée par sa date et son heure UTC |
| Catalogue | Fichier `catalog.json` du site, que le lanceur lit pour connaître les images |
| VM (machine virtuelle) | Ordinateur simulé dans VirtualBox ou VMware |
| VM maîtresse | VM Windows de fabrication, mise à jour mais jamais passée au sysprep |
| VMDK, streamOptimized | Format de disque lu par VirtualBox et VMware ; « streamOptimized » = version compressée |
| Sysprep | Outil Windows qui efface l'identité de la machine pour pouvoir la copier |
| OOBE | Premier démarrage guidé de Windows, automatisé ici |
| Agent LabInit | Programme de l'image qui configure chaque VM à son premier démarrage |
| PREPARER.cmd | Script du CD d'outils : agent, nettoyage, vérifications, sysprep |
| Packer | Outil qui fabrique les images Debian automatiquement |
| Guest Additions / VMware Tools | Outils invités : écran adapté, presse-papiers, arrêt propre |
| Partition Recovery | Petite partition de réparation créée par Windows, supprimée de nos images |
| TPM | Puce de sécurité exigée par Windows 11, absente des VM |
| BIOS / EFI | Deux façons de démarrer un ordinateur ; nos images démarrent en BIOS |
| NAT | Mode réseau qui donne accès à Internet par l'hôte |
| VPN | Connexion privée vers le réseau de l'établissement |
| SSH / OpenSSH | Connexion sécurisée à distance vers le serveur ; le client OpenSSH est inclus dans Windows 10 et 11 |
| WinSCP | Logiciel Windows de transfert de fichiers vers un serveur, avec reprise après coupure |
| winget | Outil d'installation de logiciels inclus dans Windows |
| tmux | Programme qui garde une session ouverte sur le serveur, même si la connexion coupe |
| rsync | Commande de copie de fichiers entre deux machines, capable de reprendre |
| Publier | Rendre une image disponible dans le lanceur (`vmfactory publish`) |
| Script (partie 4) | Programme publié par l'enseignant dans `scripts/` pour installer un logiciel dans une VM existante |
| Version d'un script | Numéro du script d'installation (pas celui du logiciel) ; l'augmenter fait apparaître « Mise à jour disponible » |
| Version du lanceur | Numéro AAAAMMJJ.HHMM (date et heure de compilation, heure de Paris) ; un bandeau orange prévient les élèves d'une version plus récente |

### Fichiers du dépôt utiles pour les images

| Fichier | Rôle |
| --- | --- |
| `templates/<modèle>/template.toml` | Nom, compte, matériel par défaut, ISO, version de l'agent |
| `tools/vmfactory` | Fabriquer, publier, lister, nettoyer les images |
| `tools/make-model-iso.sh`, `tools/model/` | CD d'outils : PREPARER.cmd et prepare-model.ps1 (Windows), preparer.sh (Linux installé à la main) |
| `tools/check-disk.sh` | Contrôle d'un disque Windows avant publication |
| `tools/build-launcher.sh` | Compile le lanceur Windows et Linux sur le serveur |
| `tools/verifier.sh` | Vérifie tout le projet (scripts, fiches, lanceur) sans rien modifier |
| `tools/deploy.sh` | Installe une nouvelle version livrée en zip (chapitre 6) |
| `docs/MAINTENANCE.md` | Gestes de maintenance, du plus courant au plus rare |
| `scripts/<logiciel>/` | Logiciels de la partie 4 : `script.toml` et `linux.sh` / `windows.ps1` |
| `docs/SCRIPTS.md` | Documentation de référence des scripts |
| `server/apache/vmfactory.conf` | Modèle de la configuration du site (pas de cache pour lanceur, scripts, accueil) |
| `agents/windows/` | Agent LabInit Windows et son installation |
| `builders/windows/cleanup.ps1`, `sysprep-unattend.xml.tpl` | Nettoyage avant sysprep, fichier de réponses de sysprep |
| `builders/debian/`, `templates/debian-*/preseed.cfg` | Fabrication automatique des Debian |
| `agents/linux/` | Agent LabInit Linux |
| `templates/pfsense/`, `agents/freebsd/labinit.sh` | Base de pfSense, script post-install, agent pfSense |
| `docs/IMAGES-FINALES.md` | Tableau de suivi des versions publiées |
| `docs/PFSENSE.md`, `docs/WINDOWS.md` | Détails techniques de pfSense et de Windows |
| `CHANGES-WINDOWS.md` | Historique des modifications de la partie Windows |
