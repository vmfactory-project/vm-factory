# Ajouter un nouveau modèle de VM ou une nouvelle fonctionnalité

## A. Nouvelle version d'un OS déjà géré (le plus simple)
Exemples : Debian 13, Windows 10, Windows Server 2022.
```bash
./tools/vmfactory new-template debian-13 --from debian-cli
nano templates/debian-13/template.toml      # nom, ISO (base_url + pattern), matériel…
./tools/vmfactory validate debian-13 && ./tools/vmfactory build debian-13 && ./tools/vmfactory publish debian-13
```
C'est tout : le modèle apparaît dans le catalogue, donc dans l'interface des étudiants, sans toucher au lanceur.

### Référence de `template.toml`
| Champ | Sens |
|---|---|
| `id` | identique au nom du dossier (minuscules, chiffres, tirets) |
| `name`, `description`, `notes` | affichés aux étudiants |
| `os` | `linux`, `windows` ou `freebsd` : détermine l'agent et le script de fonctionnalité utilisés |
| `role` | `endpoint` (VM normale) ou `router` (pfSense : une seule par labo, reçoit les 3 réseaux) |
| `builder` | dossier de `builders/` qui sait installer cette famille |
| `user`, `password` | compte principal (aussi utilisé par Packer pour se connecter) |
| `[hw]` | `cpus`, `memory_mb`, `disk_gb`, `nic_model` (`e1000` ou `e1000e`), `max_nics`, `vbox_ostype` (`VBoxManage list ostypes`), `vmware_guestos` |
| `[iso]` | `kind = "file"` (`path` dans `isos/`) · `"url"` (`url` + `sha256`) · `"listing"` (dossier de miroir avec `SHA256SUMS`, `pattern` regex) |
| `[build]` | variables passées telles quelles au builder (doivent y être déclarées : `variable "…"`) |

## B. Un autre Linux (Linux Mint, AlmaLinux, Ubuntu, Fedora…) : installation à la main
Méthode recommandée, sans code : procédure enseignant, chapitre « Ajouter un autre Linux ». En résumé :
VM maîtresse installée à la main (BIOS, SATA, `/` en dernier sans LVM, compte `labo`, NetworkManager, outils invités),
clone, `sudo bash preparer.sh` depuis le CD d'outils (`tools/make-model-iso.sh`), puis
`./tools/vmfactory new-template <id> --manuel`, fiche à remplir (dont `family`), et `publish <id> --disk <disque>`.

L'agent Linux (`agents/linux/lab-init.sh`) règle le réseau avec NetworkManager sur ces systèmes (première carte
Ethernet, quel que soit son nom) et avec ifupdown sur les images Debian du projet ; il agrandit ext4, xfs et btrfs.
Les fonctionnalités et scripts Linux déclarent les familles qu'ils prennent en charge (`families`, absent = debian).

Variante automatique (pour un enseignant à l'aise avec Packer) : un builder `builders/<nom>/` qui respecte le contrat de
`builders/debian/` (mêmes variables, `disk_interface = "ide"` sur q35, disque `disk.qcow2`, aucune identité propre, agent
installé). Ubuntu : autoinstall ; AlmaLinux/Rocky : kickstart.

## C. Une nouvelle fonctionnalité (aucune VM à reconstruire)
Créez `features/<id>/` :
```
feature.toml        nom, description, paramètres
linux.sh            (si applicable)     exécuté en root dans la VM
windows.ps1         (si applicable)     exécuté en SYSTEM dans la VM
freebsd.sh          (si applicable)
```
`feature.toml` :
```toml
name = "Serveur de fichiers Samba"
description = "Partage /srv/partage accessible à tous."
[[param]]
key = "share"
label = "Nom du partage"
default = "partage"
```
**Dans un script Linux** : les variables `LAB_HOSTNAME`, `LAB_IP`, `LAB_PREFIX`, `LAB_GATEWAY`, `LAB_DNS`, `LAB_USER`, `LAB_ADMIN_PASSWORD`…
sont disponibles, ainsi que vos paramètres sous la forme `LAB_F_<ID>_<CLÉ>` (en majuscules, tirets → `_`), ex. `LAB_F_SAMBA_SHARE`.
Le script doit être **relançable sans dégât** et se terminer par un code ≠ 0 en cas d'échec.

**Dans un script Windows** : première ligne `param($Lab, $Params)` ; `$Lab` = contenu de `lab.json` (`$Lab.network.ip`, `$Lab.hostname`, `$Lab.admin_password`…),
`$Params` = vos paramètres (`$Params.share`). Terminez par **`exit 3010`** si un redémarrage est nécessaire : l'agent redémarre puis continue avec la fonctionnalité suivante.
Pour exécuter quelque chose *après* ce redémarrage, déposez un script dans `C:\ProgramData\LabInit\hooks\` (voir `features/ad-ds/windows.ps1`).

Puis : `./tools/vmfactory catalog`. La fonctionnalité apparaît **immédiatement** dans l'interface des étudiants.
Elle ne s'applique qu'aux systèmes pour lesquels un script existe. Une fonctionnalité sans script mais avec `launcher_handled = ["freebsd"]` est gérée par le lanceur lui-même (cas de « DMZ isolée »).

### Tester une fonctionnalité rapidement
Dans une VM déjà démarrée : `sudo env LAB_IP=… LAB_PREFIX=24 LAB_GATEWAY=… LAB_HOSTNAME=test bash features/<id>/linux.sh`, ou en PowerShell
`.\windows.ps1 -Lab (Get-Content C:\ProgramData\LabInit\current\lab.json -Raw | ConvertFrom-Json) -Params @{}`.

## D. Modifier le plan d'adressage
`config/vmfactory.toml` (`[[network.subnet]]`) puis `vmfactory catalog`. L'ordre compte : le premier réseau devient le LAN de pfSense (accès à l'interface web) ;
au plus **3 réseaux** (4 cartes en tout, limite de `max_nics`). L'étudiant peut aussi modifier les réseaux dans l'interface.
