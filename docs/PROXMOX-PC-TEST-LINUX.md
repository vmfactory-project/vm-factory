# PC de test Linux sous Proxmox (Debian 13 + VirtualBox + lanceur)

Marche à suivre validée le 3 novembre 2026 (VM `lf-eleve-linux` de François). Elle sert à simuler un PC d'élève :
VirtualBox tourne dans la VM Proxmox, les VM du labo (pfSense, Windows Server, Windows 11…) tournent dans VirtualBox.

Serveur de déploiement : `vmfactory.labo.internal` = **192.0.2.10** (VM `srv-vmfactory` sur le Proxmox, Apache + certificat de l'établissement).

## 1. Réglages de la VM dans Proxmox (VM éteinte)
| Réglage | Valeur |
|---|---|
| Processeurs | **1 socket, 8 cœurs** |
| Type de processeur | **`host`** — indispensable ; drapeau `nested-virt` sur « activé » s'il est proposé |
| Mémoire | **16 Go**, « Ballooning » **décoché** (Mémoire → Avancé) |
| Disque | 170 Go minimum, 250 Go conseillés (images en cache + copies des disques des VM) |
| BIOS | **SeaBIOS** (par défaut). Pas d'UEFI/Secure Boot : les modules de VirtualBox ne se chargeraient pas |
| Réseau | pont qui joint le serveur 192.0.2.10 et Internet |

* Si le champ **Type** est grisé : il manque au compte le droit de lire les nœuds (`Sys.Audit` sur `/nodes`, rôle `PVEAuditor`)
  — demander au professeur, ou qu'il le règle lui-même.
* Les valeurs en orange ne s'appliquent qu'après un **arrêt complet** depuis Proxmox (Arrêter puis Démarrer), pas un redémarrage de Debian.

## 2. Installer Debian 13
Sélection des logiciels : **Xfce** (bureau léger, nécessaire pour le lanceur et les fenêtres des VM), **serveur SSH**, **utilitaires usuels**.
Changer les mots de passe si la VM est un clone : `passwd` (son compte) et `sudo passwd root`.

Vérifier que la virtualisation arrive bien dans la VM :
```bash
egrep -c '(vmx|svm)' /proc/cpuinfo     # doit afficher plus de 0 ; 0 = revoir le type de processeur (étape 1)
```

### Disque agrandi dans Proxmox, mais pas dans Debian (VM clonée)
Si `df -h /` affiche bien moins que la taille du disque (ex. 19 Go sur 170 Go), la partition d'échange placée après `sda1`
l'empêche de grandir. Prendre un **instantané Proxmox**, puis :
```bash
lsblk                                   # sda 170G ; sda1 petit ; sda2 (étendue) + sda5 [SWAP]
sudo apt install -y cloud-guest-utils parted
sudo swapoff -a
sudo parted -s /dev/sda rm 5 && sudo parted -s /dev/sda rm 2
sudo growpart /dev/sda 1 && sudo resize2fs /dev/sda1
sudo sed -i '/\sswap\s/d' /etc/fstab && sudo rm -f /etc/initramfs-tools/conf.d/resume
sudo fallocate -l 2G /swapfile && sudo chmod 600 /swapfile && sudo mkswap /swapfile
echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab && sudo swapon -a
sudo update-initramfs -u && sudo reboot
# après : lsblk (une seule partition sda1), df -h /, sudo swapon --show (/swapfile)
```

## 3. Mettre Debian à jour (sinon VirtualBox ne peut pas compiler son module)
```bash
sudo apt update
sudo apt full-upgrade -y
sudo apt install -y build-essential linux-headers-amd64
sudo reboot
```
`linux-headers-amd64` (et non `linux-headers-$(uname -r)`) suit chaque nouveau noyau : le module de VirtualBox sera recompilé
tout seul aux mises à jour suivantes.

## 4. Installer VirtualBox 7.2
Sur virtualbox.org → Linux downloads → **Debian 13** (`virtualbox-7.2_…~Debian~trixie_amd64.deb`), puis dans le dossier du fichier :
```bash
sudo apt install -y ./virtualbox-7.2_*_amd64.deb     # le « ./ » fait aussi installer les dépendances
sudo usermod -aG vboxusers $USER
```
Se déconnecter / reconnecter, puis vérifier :
```bash
uname -r                       # noyau à jour
sudo /sbin/vboxconfig          # (re)compile les modules ; à relancer si un message « problems setting up VirtualBox » est apparu
systemctl is-active vboxdrv    # active
VBoxManage --version           # 7.2.x
groups | grep vboxusers
```

### Bannir KVM (indispensable sous Debian 13)
Depuis Linux 6.12, le module KVM réserve la virtualisation dès son chargement : VirtualBox refuse alors de démarrer
les VM (`VERR_VMX_IN_VMX_ROOT_MODE`). Ce PC n'a pas besoin de KVM (**à ne pas faire sur le serveur `vmfactory`**) :
```bash
sudo modprobe -r kvm_intel kvm_amd kvm 2>/dev/null; lsmod | grep kvm      # aucune ligne = OK
printf 'blacklist kvm_intel\nblacklist kvm_amd\nblacklist kvm\n' | sudo tee /etc/modprobe.d/blacklist-kvm.conf
sudo update-initramfs -u
```
(Variante qui garde KVM : `kvm.enable_virt_at_load=0` dans `GRUB_CMDLINE_LINUX_DEFAULT`, `sudo update-grub`, redémarrage.)

## 5. Joindre le serveur de déploiement
Le nom est enregistré dans le DNS de l'établissement : rien à ajouter dans `/etc/hosts`.
```bash
getent hosts vmfactory.labo.internal                       # 192.0.2.10
curl -sk https://vmfactory.labo.internal/catalog.json | head -c 100; echo
```
Si `getent` ne répond rien alors que `nslookup vmfactory.labo.internal` fonctionne : Debian réserve `.local` au mDNS.
Dans `/etc/nsswitch.conf`, ligne `hosts:`, mettre `files dns mdns4_minimal [NOTFOUND=return]` (le `dns` avant `mdns`).

## 6. Lancer VM Factory
```bash
wget --no-check-certificate https://vmfactory.labo.internal/launcher/vmfactory-linux-amd64
chmod +x vmfactory-linux-amd64
./vmfactory-linux-amd64
```
L'en-tête doit afficher « Serveur vmfactory.labo.internal · connecté » et VirtualBox « détecté ».
(Le certificat du serveur est embarqué dans le lanceur : rien à installer.)

## 7. Instantané Proxmox
Prendre un instantané à ce stade (par exemple « vbox-propre ») : on revient en quelques secondes à un PC d'élève neuf.

## Remarques
* Shell **fish** : les commandes ci-dessus sont pour bash. Taper `bash` d'abord, `exit` pour revenir à fish.
* Les VM Windows demandent 4 Go chacune par défaut (+ 1 Go pour pfSense) : le lanceur refuse de créer ou de démarrer
  une VM si la mémoire ou le disque disponibles ne suffisent pas, avec un message qui dit quoi faire.
* Publier une image Windows faite à la main depuis cette VM : `./tools/vmfactory publish <modèle> --disk <disque>` sur une machine
  où se trouve le projet (avec `qemu-utils`), puis copier le dossier `server/www/templates/<modèle>/<version>/` sur le serveur
  (`rsync -a … labo@192.0.2.10:~/vmfactory/server/www/templates/<modèle>/`) et y lancer `./tools/vmfactory catalog`.
