# Images définitives : marche à suivre

Objectif : une dernière série d'images, testées, puis figées pour la mise en service.
Ordre conseillé : **1. pfSense 2.9.0 → 2. Debian 13 (CLI et GUI) → 3. Windows Server 2025 → 4. Windows 11 → 5. figer**.
Les anciennes versions restent publiées (et utilisables) tant que la nouvelle n'est pas validée : rien n'est cassé en cours de route.

Règles communes
* Chaque image se publie depuis le **serveur** : `./tools/vmfactory publish <modèle> --disk ~/<disque>` (le catalogue est mis à jour).
* Le port 22 des PC vers le serveur est fermé : c'est **le serveur qui va chercher** le disque (`scp labo@<IP du PC>:… ~/`).
* Une VM de fabrication ne doit **jamais redémarrer** après l'arrêt final (sysprep, `poweroff`) : premier démarrage = image « salie ».
* Tout ce qui est publié est noté dans le tableau de suivi en fin de document (version, date, testé par, résultat).

## Partie Julien : Windows Server 2025 et Windows 11

### 0. Préparer
1. Récupérer le dépôt à jour (bundle git publié sur le site par François). Fichiers utiles :
   `agents/windows/lab-init.ps1`, `agents/windows/install-agent.ps1`, `builders/windows/sysprep-unattend.xml.tpl`,
   et les `template.toml` des deux modèles (comptes, mots de passe, taille de disque).
2. Ce que contient l'agent à jour (à ne pas reprendre d'une ancienne copie) : code de sortie 2 = pas de nouvel essai,
   journal en UTF-8, libellés « Compte de connexion » / « Outils invités », règle de pare-feu « VM Factory ICMPv4 in ».
3. ISO officielles, licences : édition **Windows 11 Pro** / **Server 2025 Standard (expérience utilisateur)**, les mêmes que les images actuelles.

### 1. VM de fabrication (VirtualBox)
* **BIOS** (EFI décoché), disque **sur contrôleur SATA (AHCI)**, **VMDK** dynamique (un seul fichier, sans instantané) de la taille du `template.toml`
  (Windows 11 : 64 Go ; Server : 60 Go). Même carte réseau que pour les images actuelles.
* 2 processeurs, 4 Go de mémoire pendant la fabrication.
* Comptes : ceux de `template.toml` (Windows 11 : `labo` ; Server : `Administrateur`), mot de passe **`P@ssw0rd`**.
  Compte **local** uniquement (jamais de compte Microsoft). Clavier et formats français.

### 2. Installer et mettre à jour
1. Installation normale de Windows (Windows 11 en BIOS : mêmes contournements TPM/Secure Boot que pour l'image actuelle).
2. **Windows Update jusqu'au bout** (plusieurs redémarrages), puis Microsoft Store : ne rien installer.
3. **Ne pas installer** les Guest Additions ni les VMware Tools (le lanceur les installe à la création, selon l'hyperviseur).
   Si elles sont installées pour le confort pendant la fabrication : les **désinstaller avant sysprep**.
4. Windows Server, facultatif (création d'un contrôleur de domaine plus rapide de 2 à 4 minutes) :
   `Install-WindowsFeature AD-Domain-Services -IncludeManagementTools`. Inconvénient : le Gestionnaire de serveur affiche
   « configuration requise » sur toutes les VM Server, même sans AD. À décider ensemble.

### 3. Point important : C: doit être la dernière partition
Sinon le disque ne pourra pas être agrandi depuis le lanceur (tâche VMFactory-ExtendC). Dans PowerShell administrateur :
```powershell
Get-Partition -DiskNumber 0 | Format-Table PartitionNumber, DriveLetter, Type, Size, Offset
```
Si une partition **Recovery** se trouve après C: :
```powershell
reagentc /disable                         # WinRE est copié dans C:\Windows\System32\Recovery
diskpart                                  # puis, dans diskpart :
  list disk ; select disk 0 ; list partition
  select partition <n° de Recovery>
  delete partition override
  select volume C ; extend ; exit
reagentc /enable ; reagentc /info         # « Windows RE status: Enabled », emplacement sur C:
```
Vérifier : `Get-PartitionSupportedSize -DriveLetter C` → SizeMax = taille actuelle (aucun espace bloqué).

### 4. Nettoyer
```powershell
# Pas de « Dism ... /ResetBase » : sur Windows 11, sysprep échoue ensuite (0x800F0975, stockage réservé utilisé)
cleanmgr /sagerun:1                                              # facultatif
Remove-Item C:\Windows\Temp\* -Recurse -Force -ErrorAction SilentlyContinue
```
Windows 11 : si sysprep a déjà échoué une fois à cause d'une application du Store, voir l'étape 6.

### 5 et 6. Installer l'agent et lancer sysprep : CD d'outils PREPARER
Le CD d'outils fait tout d'un coup : copie de l'agent à jour, `install-agent.ps1`, nettoyage, vérifications, sysprep
avec le fichier de réponses (mot de passe **P@ssw0rd** inséré dans `sysprep-unattend.xml`), extinction.
1. Sur le serveur (dépôt à jour) : `./tools/make-model-iso.sh` → `work/model-tools.iso`. Pour le récupérer depuis un PC
   (port 22 fermé) : `cp work/model-tools.iso server/www/model-tools.iso && chmod 644 server/www/model-tools.iso`,
   puis `https://vmfactory.labo.internal/model-tools.iso` ; le retirer du site ensuite.
2. Dans VirtualBox, insérer `model-tools.iso` dans le lecteur de la VM (à la place de l'ISO de Windows).
3. Dans la VM : ouvrir le CD **MODELTOOLS**, double-cliquer **PREPARER.cmd** (accepter l'élévation).
   Il refuse de continuer, avec un message, si l'agent n'est pas à jour ou si **une partition se trouve après C:** (étape 3).
4. La VM s'éteint d'elle-même. **Ne plus la démarrer.** Si elle ne s'éteint pas : lire le message, et le journal
   `C:\Windows\Temp\prepare-model.log` ; échec de sysprep → `C:\Windows\System32\Sysprep\Panther\setupact.log`.
   Cause habituelle (Windows 11) : une appli du Store installée pour l'utilisateur seulement →
   `Get-AppxPackage -AllUsers <nom> | Remove-AppxPackage -AllUsers`, puis relancer PREPARER.cmd.

### 7. Publier (avec François)
1. Retirer le CD du lecteur dans VirtualBox (VM éteinte).
2. Sur le serveur : `scp "<compte>@<IP du PC>:<chemin>/win-11*.vmdk" ~/` (tous les fichiers du disque s'il est découpé).
3. Contrôle sans démarrer la VM : `sudo bash tools/check-disk.sh ~/win-11.vmdk` → « disque prêt à être publié ».
4. `./tools/vmfactory publish win-11 --disk ~/win-11.vmdk` (respectivement `win-server-2025`), puis `rm ~/win-11*.vmdk`.
   Quel que soit le disque de fabrication (VMDK, VDI, qcow2), `publish` produit **toujours** le `disk.vmdk` compressé
   que téléchargent les élèves, lisible par VirtualBox et VMware, sous Windows comme sous Linux.
5. Noter la version affichée (ex. `20261110.1432`) dans le tableau de suivi.

### 8. Tester (VirtualBox, puis VMware si possible)
| Test | Attendu |
|---|---|
| Windows Server seul, NAT | se crée, fenêtre ouverte à la fin, `labo / P@ssw0rd` administrateur |
| Server AD + DNS + DHCP (plage lan_client) + relais pfSense | dhcp-server OK au 1er essai, console DHCP verte, options 003/006/015 |
| Windows 11 sur lan_client en DHCP + jonction | adresse 10.10.20.x, passerelle, jonction OK, durée notée |
| Journal | `C:\ProgramData\LabInit\lab-init.log` : accents lisibles |
| Disque | arrêter la VM, Ressources → disque +10 Go, démarrer : C: agrandi (`extend-c.log`) |
| Paramètre faux (plage hors réseau) | un seul essai, message clair |

## Partie François : pfSense 2.9.0, Debian 13, serveur, mise en service

### 1. pfSense 2.9.0
1. Télécharger l'ISO **CE 2.9.0 DVD (amd64)** sur pfsense.org, `gunzip`, la mettre sur le PC de test.
2. Suivre docs/PFSENSE.md « Plan B » (VM VirtualBox, `post-install.sh`, IP du PC et non 10.0.2.2, montage du disque).
   Les écrans de l'installeur 2.9 peuvent différer de la 2.7.2 : garder **UFS, BIOS**, et un shell à la fin.
3. Publier : `./tools/vmfactory publish pfsense --disk ~/pfsense-build.vdi` ; vérifier `"agent": 2` dans le meta.json.
4. Tests : création avec le serveur DHCP coché (onglet), puis sans ; relais après coup ; serveur DHCP après coup ;
   DNS 86.54.11.1 ; DMZ isolée ; mot de passe admin choisi ; interface web depuis lan_server. **Si un test échoue sur 2.9,
   on reste en 2.7.2** (version 20261105.1047, déjà validée) : rien à republier.

### 2. Debian 13 (CLI puis GUI)
Fabrication automatique (Packer + QEMU) sur le **serveur**, qui a besoin de la virtualisation :
```bash
ls -l /dev/kvm || egrep -c '(vmx|svm)' /proc/cpuinfo   # /dev/kvm absent : demander à l'admin le type de CPU « host » sur Proxmox
sudo apt install -y qemu-system-x86 qemu-utils xorriso
wget -O- https://apt.releases.hashicorp.com/gpg | sudo gpg --dearmor -o /usr/share/keyrings/hashicorp.gpg
echo "deb [signed-by=/usr/share/keyrings/hashicorp.gpg] https://apt.releases.hashicorp.com $(. /etc/os-release; echo $VERSION_CODENAME) main" | sudo tee /etc/apt/sources.list.d/hashicorp.list
# si « apt update » répond que trixie n'existe pas chez HashiCorp : remplacer trixie par bookworm dans ce fichier
sudo apt update && sudo apt install -y packer
cd ~/vmfactory && ./tools/vmfactory check                # tout doit être « présent »
df -h ~                                                  # 40 Go libres au moins
```
Passer les deux modèles en Debian 13 (le nom n'est figé qu'à la publication : à faire juste avant le build) :
```bash
for t in debian-cli debian-gui; do
  sed -i -e 's/Debian 12/Debian 13/g' \
         -e 's#cdimage/archive/latest-oldstable/amd64/iso-cd/#cdimage/release/current/amd64/iso-cd/#' \
         -e 's/debian-12/debian-13/' templates/$t/template.toml
  grep -n "Debian 1\|base_url\|pattern" templates/$t/template.toml
done
./tools/vmfactory build debian-cli          # 15 à 30 min ; --gui pour voir l'écran en cas de blocage
./tools/vmfactory publish debian-cli
./tools/vmfactory build debian-gui && ./tools/vmfactory publish debian-gui
```
Tests : connexion `labo / P@ssw0rd` ; `sudo -s` et `su -` demandent un mot de passe ; disque agrandi suivi ; fonctionnalités
web, DNS, DHCP (dont une plage d'un autre réseau), jonction au domaine (GUI) ; clavier AZERTY ; session automatique (GUI).
Si `/dev/kvm` est impossible à obtenir : ne pas lancer `--tcg` (plusieurs heures) ; on fera une installation manuelle.

### 3. Figer (une fois les 5 images validées)
```bash
cd ~/vmfactory
packer plugins installed                     # noter la version exacte du plugin qemu (ex. 1.1.4)
# builders/*/build.pkr.hcl : version = ">= 1.1.0"  ->  version = "= <version notée>"
./tools/vmfactory prune --keep 1             # supprime les anciennes versions des images
./tools/vmfactory catalog && ./tools/build-launcher.sh
git add -A && git commit -m "Images définitives" && git tag -a v1.0 -m "VM Factory 1.0 : images définitives"
```
* Sauvegarde : copier `server/www/templates/` (les images) et `config/vmfactory.toml` hors du serveur (disque partagé de l'établissement).
* Le `server/certs/vmfactory.key` reste uniquement sur le serveur ; il est déjà exclu de git.

## Tableau de suivi
| Image | Version publiée | Date | Testé par | VirtualBox | VMware | Remarques |
|---|---|---|---|---|---|---|
| pfSense 2.9.0 | 20261106.1525 | 06/11/2026 | François | OK | non testé | DNS 86.54.11.1, clavier AZERTY, mot de passe admin, serveur DHCP et relais à la création et VM allumée |
| Debian 13 CLI | 20261118.1015 | 18/11/2026 | François | OK | non testé | Guest Additions officielles (scripts de la partie 4) ; DHCP via relais, jonction AD, sudo/su, disque/CPU/RAM agrandis. Republiée le 19/11 après un publish interrompu (même disque) |
| Debian 13 GUI | 20261119.0757 | 19/11/2026 | François | OK | non testé | 1.1 : gvfs-backends, smbclient, cifs-utils (smb:// dans Thunar validé avec Windows Server). Guest Additions 7.2.22, jonction AD, disque/CPU/RAM agrandis. Un blocage unique observé une fois au 1er démarrage |
| Windows Server 2025 | 20261116.1303 | 16/11/2026 | François | OK | non testé | AD DS, DHCP, DNS, IIS ; démarrage du contrôleur 3 à 5 min ; arrêt OK |
| Windows 11 | 20261116.1435 | 17/11/2026 | François | OK | non testé | DHCP + jonction AD en moins de 2 min, arrêt, C: agrandi automatiquement |
| AlmaLinux 10.3 (`almalinux`) | 20261130.1550 | 02/12/2026 | François | OK | non testé | Premier modèle « Ajouter un autre Linux » (VM maîtresse + preparer.sh, famille redhat). IP fixe via NetworkManager, compte labo, sudo, Internet, DNS, SELinux (étiquette du profil réseau correcte), CPU/RAM/disque agrandis (xfs). À tester : IP dynamique, VMware. Partie 4 : aucun logiciel (scripts écrits pour Debian) |
