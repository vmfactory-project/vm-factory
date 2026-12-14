# Déployer sur Proxmox

## Schéma recommandé : une VM « vmfactory » qui fait tout
Une seule VM Debian dans Proxmox :
* **fabrique** les templates (Packer + QEMU/KVM) ;
* **stocke** les résultats (`work/` et `server/www/`) ;
* **sert** les fichiers en HTTPS (Apache, certificat de l'établissement).

C'est le cas du serveur actuel : `srv-vmfactory` (192.0.2.10, compte `labo`, dossier `~/vmfactory`).

Pourquoi une VM et pas un conteneur LXC ? Packer lance des machines virtuelles (QEMU/KVM) : il faut un vrai noyau avec `/dev/kvm`,
donc une **VM avec virtualisation imbriquée**. (Variante : construire sur un PC Linux de salle avec `/dev/kvm`, puis copier `server/www/` par `rsync` vers un serveur web plus léger.)

## 1. Activer la virtualisation imbriquée (une fois, sur l'hôte Proxmox, en root)
```bash
cat /sys/module/kvm_intel/parameters/nested    # Intel : doit afficher Y ou 1   (AMD : kvm_amd)
# Si N ou 0 :
echo "options kvm_intel nested=Y" > /etc/modprobe.d/kvm-nested.conf     # AMD : options kvm_amd nested=1
# puis redémarrer l'hôte, ou : modprobe -r kvm_intel && modprobe kvm_intel   (aucune VM ne doit tourner)
```
La plupart des Proxmox récents l'ont déjà activé.

## 2. Créer la VM
Interface web : *Create VM* — **CPU : Type = `host`** (indispensable), 4 cœurs, 8 Go de RAM, disque 300 Go (ajustez selon votre stockage), réseau `virtio` sur le bridge de votre réseau interne.
En ligne de commande :
```bash
qm create 9100 --name vmfactory --ostype l26 --cores 4 --cpu host --memory 8192 \
  --net0 virtio,bridge=vmbr0 --scsihw virtio-scsi-single --scsi0 local-lvm:300,discard=on,iothread=1 \
  --ide2 local:iso/debian-12-netinst.iso,media=cdrom --boot 'order=ide2;scsi0' --agent 1
qm start 9100
```
Installez Debian 12 ou 13 (sans bureau, avec SSH). Donnez-lui une **IP fixe** (par exemple `10.0.0.10`) et, idéalement, un **nom DNS** (`vmfactory.labo.internal`).

## 3. Préparer la VM
```bash
sudo apt install -y git unzip tmux
unzip vmfactory.zip && cd vmfactory && git init   # le dépôt git du projet vit sur ce serveur
sudo ./tools/setup-build-host.sh                  # Packer, QEMU, Go, Python
# se déconnecter/reconnecter (groupe kvm)
ls -l /dev/kvm                                    # DOIT exister ; sinon retour à l'étape 1
cp config/vmfactory.example.toml config/vmfactory.toml && nano config/vmfactory.toml
./tools/vmfactory check
```

## 4. Voir une installation en cours (debug)
Les builds tournent sans écran (`headless`). Packer affiche une adresse VNC du type `127.0.0.1:59xx` pendant le build.
Depuis votre PC : `ssh -L 5900:127.0.0.1:59xx utilisateur@vmfactory.labo.internal` puis un client VNC sur `localhost:5900`.
(`vmfactory build … --gui` n'est utile que si la VM a un écran/bureau.)

## 5. Mettre en ligne
Déposez le certificat délivré par l'établissement (`server/certs/vmfactory.crt`) et sa clé (`server/certs/vmfactory.key`, créée avec
la demande, elle ne quitte jamais le serveur), puis :
```bash
sudo ./tools/setup-apache.sh                       # Apache + certificat, teste le catalogue
./tools/build-launcher.sh                          # lanceurs Windows/Linux avec certificat de l'établissement + adresse embarqués
./tools/vmfactory catalog
```
Ouvrez `https://vmfactory.labo.internal/` depuis un poste. Détails : `docs/SERVEUR-APACHE.md`.

## 6. Exploitation
* **Mettre à jour un template** : `vmfactory build <id>` puis `vmfactory publish <id>`. Les nouveaux labos utilisent la nouvelle version ; les labos existants gardent la leur.
* **Faire le ménage** : `vmfactory prune --keep 2` (versions publiées) ; supprimez les anciens dossiers de `work/<id>/`.
* **Sauvegardes** : `server/certs/` (certificat et **clé privée** du serveur), `isos/`, `config/`, et ce dépôt (dossier `.git`). Les disques publiés se refont à partir des ISO, mais c'est long : un instantané Proxmox est le plus simple.
* **Instantané Proxmox** de la VM avant chaque changement important.
* **Pare-feu** : ouvrir 443 (et 80) vers les postes étudiants seulement.
* **Débit** : une image fait 2 à 12 Go ; si 30 étudiants téléchargent en même temps, prévoyez le débit réseau (ou demandez-leur d'échelonner). Le lanceur reprend un téléchargement interrompu et garde les images en cache.

---

# Environnement de test sur Proxmox : serveur + PC d'élèves simulés

Objectif : tester VM Factory sans dépendre de la RAM d'un PC de salle. Trois VM sur Proxmox :

| VM | Rôle | Ressources conseillées |
|---|---|---|
| `vmfactory-srv` | serveur de déploiement (`vmfactory.labo.internal`) ; peut aussi fabriquer les images | 4 vCPU, 8 Go, 300 Go (150 Go sans builds) |
| `lf-eleve-linux` | PC d'élève sous Linux Mint : VirtualBox et/ou VMware + lanceur | 8 vCPU, 16 Go, 250 Go |
| `lf-eleve-win` | PC d'élève sous Windows 11 : VirtualBox et/ou VMware + lanceur | 8 vCPU, 20 Go, 250 Go |

Un PC d'élève doit pouvoir faire tourner pfSense (1 Go) + Windows Server (4 Go) + Windows 11 (4 Go) + son propre système.
**Pas de conteneur LXC** : VirtualBox, VMware et QEMU/KVM ont besoin de leur propre noyau. Il faut des **VM avec virtualisation
imbriquée** (VirtualBox tourne dans la VM de Proxmox, les VM du labo tournent dans VirtualBox).

## 0. À demander à l'administrateur Proxmox
* La **virtualisation imbriquée** activée sur l'hôte (voir étape 1 plus haut) et le **type de CPU `host`** pour ces VM.
* Les ressources du tableau, **sans ballooning** (la RAM doit rester réservée aux VM imbriquées).
* Un pont réseau donnant accès à **Internet** et une **IP fixe** pour le serveur (ou une réservation DHCP).
* Les ISO : Debian 12 netinst, Linux Mint 22 Cinnamon, Windows 11 (français).
* Un accès à la **console noVNC** des trois VM (et un compte avec droit de créer des instantanés, utile pour revenir à un PC « propre »).

Le script `tools/proxmox/create-test-env.sh` crée les trois VM avec ces réglages (à lancer en root sur l'hôte Proxmox ;
sans `--apply`, il affiche seulement les commandes). Les noms d'ISO, du stockage et du pont se règlent en tête du script.

## 1. Serveur de déploiement
Le serveur `srv-vmfactory` est déjà en place (Apache + certificat de l'établissement). Pour en installer un nouveau, suivre les
§ 2, 3 et 5 plus haut. (L'ancienne procédure de migration depuis Caddy/Docker a été retirée : elle ne sert plus.)

## 2. Nom du serveur pour les PC d'élèves
Les lanceurs contactent `https://vmfactory.labo.internal`. Faire pointer ce nom vers la **nouvelle IP** :
* un enregistrement DNS demandé à l'administrateur (c'est la règle : **pas de modification de `/etc/hosts`** sur les PC).
Test : ouvrir `https://vmfactory.labo.internal/` (avertissement de certificat normal dans le navigateur ; le lanceur, lui, l'accepte).

## 3. PC d'élève Linux (`lf-eleve-linux`)
1. Installer Linux Mint (console noVNC). Vérifier la virtualisation : `egrep -c '(vmx|svm)' /proc/cpuinfo` doit afficher plus de 0.
2. VirtualBox 7.1 depuis virtualbox.org (paquet `.deb` pour Ubuntu 24.04), puis `sudo usermod -aG vboxusers $USER` et se reconnecter.
   VMware Workstation Pro (gratuit) en option, pour tester les deux hyperviseurs.
3. Lanceur : `wget https://vmfactory.labo.internal/launcher/vmfactory-linux-amd64 --no-check-certificate && chmod +x vmfactory-linux-amd64 && ./vmfactory-linux-amd64`.
4. **Instantané Proxmox** « propre » à ce stade : on revient en quelques secondes à un PC d'élève neuf.

## 4. PC d'élève Windows 11 (`lf-eleve-win`)
1. Installer Windows 11 (console noVNC ; UEFI et TPM virtuel sont fournis par la VM).
2. **Désactiver Hyper-V côté Windows**, sinon VirtualBox tourne en mode très lent (icône de tortue) :
   * Sécurité Windows → Sécurité de l'appareil → Isolation du noyau → **Intégrité de la mémoire : désactivée** ;
   * PowerShell administrateur : `bcdedit /set hypervisorlaunchtype off`, puis redémarrer.
   Vérification : Gestionnaire des tâches → Performance → Processeur → « Virtualisation : Activé ».
3. VirtualBox 7.1 (et/ou VMware Workstation Pro), puis le lanceur `https://vmfactory.labo.internal/launcher/vmfactory-windows-amd64.exe`.
4. **Instantané Proxmox** « propre ».

## 5. Tests à mener
* Labo complet pfSense + Windows Server (Active Directory) + Windows 11 (jonction au domaine), sous VirtualBox puis VMware.
* Suivi de la configuration Windows (colonne État) et ouverture de la fenêtre à la fin.
* Partage d'images entre les deux PC d'élèves (« Ouvrir le dossier ») et mode hors ligne (serveur arrêté).
* Mise à jour d'une image : `publish` d'une nouvelle version, l'ancienne doit disparaître du cache des PC d'élèves.
