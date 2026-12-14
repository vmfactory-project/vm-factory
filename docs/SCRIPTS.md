# Ajouter des logiciels dans une VM existante (scripts)

La partie **« 4. Ajouter des logiciels »** du lanceur installe un logiciel dans une VM **déjà créée ou adoptée,
allumée** : l'élève choisit la VM, puis le logiciel dans la liste ; le journal défile en direct. La liste vient du
dossier `scripts/` du serveur : l'enseignant y ajoute ou modifie des scripts, sans recompiler le lanceur ni refaire
d'image.

## Comment ça marche

1. `./tools/vmfactory catalog` publie chaque script (`server/www/scripts/<id>/`) avec sa version et son empreinte.
2. Le lanceur télécharge le script (une copie reste sur le PC, dans le dossier de VM Factory), le copie dans la VM par
   ses **outils invités** (VirtualBox : `VBoxManage guestcontrol`, Guest Additions ; VMware : `vmrun`, VMware Tools),
   puis le lance **en administrateur** :
   * Linux : avec le compte de la VM et `sudo` (mot de passe du compte), ou directement en root ;
   * Windows : avec le compte **Administrateur intégré** (le seul dont les commandes ainsi lancées ont les droits
     complets). Il est activé et caché de l'écran de connexion sur les Windows 11 créés par VM Factory.
3. Le journal est gardé dans la VM : `/var/log/vmfactory/<id>.log` (Linux), `C:\ProgramData\VMFactory\logs\<id>.log`
   (Windows). Une réussite est retenue avec la version du script ; si l'enseignant publie une version plus récente,
   le lanceur affiche « mise à jour disponible ».

Conditions : VM allumée et démarrée jusqu'au bout, outils invités présents (images VM Factory : oui ; VM adoptée :
à installer), accès à Internet si le script télécharge des paquets. pfSense n'est pas concerné.

## Ajouter un logiciel (enseignant, sur le serveur)

```bash
cd ~/vmfactory
./tools/vmfactory new-script serveur-ftp --name "Serveur FTP" --os linux    # ou --os windows, --os both
nano scripts/serveur-ftp/script.toml        # nom, description, version, durée, conflits, message, paramètres
nano scripts/serveur-ftp/linux.sh           # le script d'installation
bash -n scripts/serveur-ftp/linux.sh        # vérification de syntaxe
./tools/vmfactory catalog                   # publication : visible dans les lanceurs à la prochaine actualisation
git add scripts/serveur-ftp && git commit -m "Script : serveur FTP"
```

### script.toml

| Clé | Rôle |
|---|---|
| `name`, `description` (+ `_en`) | Texte affiché dans le lanceur |
| `version` | **À augmenter à chaque modification** : les VM qui ont l'ancienne version affichent « mise à jour disponible » |
| `duration` | Durée indicative (« 5 à 10 min ») |
| `conflicts` | Scripts ou fonctionnalités incompatibles sur la même VM (ex. `["nginx", "web-server"]` : même port 80) |
| `families` | Familles Linux pour lesquelles `linux.sh` est écrit (ex. `["debian", "ubuntu"]`). Absent = `["debian"]`. Le script n'est pas proposé sur un modèle d'une autre famille (`family` de son `template.toml` : AlmaLinux = `redhat`, Linux Mint = `ubuntu`) |
| `message` (+ `_en`) | Texte affiché après une réussite ; `{ip}` = adresse de la VM, `{name}` = son nom, `{<clé>}` = valeur d'un paramètre |
| `[[param]]` | Champ saisi dans le lanceur : `key`, `label`, `default`. Le script le reçoit dans `VMF_P_<CLÉ EN MAJUSCULES>` |

### Règles d'écriture d'un script

* **Relançable sans risque** : une mise à jour ou un nouvel essai relance le même script sur une VM où il a déjà
  tourné (`apt-get install` est sans risque ; ne pas écraser les données de l'élève).
* **Échec = code de sortie non nul** (Linux : `set -euo pipefail` ; Windows : `$ErrorActionPreference = 'Stop'`).
* Linux : exécuté en root par bash, `DEBIAN_FRONTEND=noninteractive` déjà positionné, pas de saisie possible.
* Windows : exécuté par Windows PowerShell 5.1 en administrateur ; pas de bloc `param()` (les paramètres arrivent dans
  `$env:VMF_P_<CLÉ>`).
* Terminer par une vérification (ex. `curl` sur le service) et un message clair.
* Retirer un script : supprimer son dossier, puis `./tools/vmfactory catalog`.

## Scripts fournis

| Script | Système | Contenu | Adresse / accès |
|---|---|---|---|
| `nginx` | Linux | Nginx + page d'accueil (nom, adresse) | `http://<IP>/` |
| `apache` | Linux | Apache + PHP + page d'accueil | `http://<IP>/` |
| `glpi` | Linux | GLPI (dernière version ou celle demandée) + MariaDB, avec le serveur web déjà présent (Nginx ou Apache) ou, à défaut, Apache ; inventaire activé ; compte administrateur choisi (par défaut labo / P@ssw0rd, le compte unique du labo, appliqué à la première installation ; le compte glpi est alors désactivé) ; comptes de démonstration tech/tech, normal/normal, post-only/postonly | `http://<IP>/` |
| `glpi-agent` | Linux (Debian, AlmaLinux), Windows | Agent GLPI officiel (dernière version), relié au serveur GLPI indiqué, inventaire envoyé tout de suite puis toutes les heures | GLPI > Parc > Ordinateurs |
| `samba` | Linux | Dossier partagé `/srv/samba/<partage>` en lecture et écriture pour le compte choisi (groupe sambashare) | `\\<IP>\<partage>` |
| `ftp` | Linux | vsftpd : comptes de la VM, chacun enfermé dans son dossier personnel ; mode passif 40000-40100 | `ftp://<IP>/` |
| `phpmyadmin` | Linux | MariaDB + phpMyAdmin (dernière version officielle) sous Apache, compte administrateur de la base | `http://<IP>/phpmyadmin/` |
| `wordpress` | Linux | WordPress en français (wp-cli) sous Apache + MariaDB, compte administrateur choisi | `http://<IP>/wordpress/` |
| `docker` | Linux | Docker + Docker Compose (paquets Debian), compte de la VM dans le groupe docker | `docker run hello-world` |
| `zabbix-server` | Linux | Zabbix (dépôt officiel, 8.0 par défaut) : serveur, interface web sous Apache sans assistant, base MariaDB, agent 2 ; interface en français ; compte administrateur labo / P@ssw0rd (remplace Admin / zabbix à la première installation) | `http://<IP>/zabbix/` |
| `zabbix-agent` | Linux (Debian, AlmaLinux), Windows | Agent Zabbix 2 (dépôt officiel) relié au serveur indiqué ; AlmaLinux : port 10050 ouvert dans le pare-feu | à déclarer dans Zabbix |
| `cockpit` | Linux (Debian, AlmaLinux) | Cockpit, administration web de la VM (services, journaux, stockage, réseau, terminal) ; connexion avec le compte de la VM | `https://<IP>:9090/` |
| `ansible` | Linux (Debian, AlmaLinux) | ansible-core, clé SSH du compte, dossier `~/ansible` (inventaire `[lab]`, `ansible.cfg`, `ping.yml`) | `cd ~/ansible && ansible lab -m ping` |
| `kea-dhcp` | AlmaLinux | Serveur DHCP Kea : un réseau /24 (celui de la VM par défaut, plage .100-.200), passerelle, DNS, domaine ; autre réseau : relais DHCP de pfSense vers la VM. **Un seul serveur DHCP par réseau** : couper celui de pfSense | baux : `/var/lib/kea/kea-leases4.csv` |
| `freeipa-server` | AlmaLinux | Domaine FreeIPA (annuaire, Kerberos, certificats, DNS intégré au choix) ; **4 Go de mémoire** et IP fixe ; nom complet `<vm>.<domaine>` (par défaut `ipa.labo.internal`) ; compte admin / P@ssw0rd ; 10 à 20 min | `https://<nom complet>/` |
| `freeipa-client` | AlmaLinux | Inscrit la VM dans le domaine FreeIPA (adresse et nom complet du serveur) ; dossier personnel créé à la première connexion | `ssh <compte>@<IP>` |
| `telnet-tftp` | Windows | Clients Telnet et TFTP (Windows Server et Windows 11) | `telnet`, `tftp` |
| `outils-admin` | Windows | PuTTY, WinSCP, Notepad++, 7-Zip, Wireshark par Chocolatey (Npcap à installer à la main pour capturer) | menu Démarrer |

Les scripts sous Apache (`phpmyadmin`, `wordpress`, `zabbix-server`) s'installent à une adresse propre (`/phpmyadmin`,
`/wordpress`, `/zabbix`) : ils cohabitent entre eux et avec GLPI (installé sous Apache) sur la même VM.

Scripts AlmaLinux (famille `redhat`, 02/12) : `dnf`, pare-feu firewalld ouvert par le script, SELinux laissé actif.
FreeIPA : ne pas renommer la VM ni changer son adresse après l'installation (le nom complet est dans les
certificats) ; depuis un poste, utiliser l'adresse du serveur comme DNS ou ajouter « IP nom complet » au fichier hosts.
Le lanceur attend aussi la fin d'un `dnf` en cours (makecache au démarrage) avant de lancer un script.

## Dépannage

| Message | Cause | Solution |
|---|---|---|
| « les outils invités de la VM ne répondent pas » | VM encore en démarrage, ou Guest Additions / VMware Tools absents | Attendre le bureau ; VM adoptée : installer ses outils invités ; Debian CLI publiée avant le 18/11 : recréer la VM |
| « compte ou mot de passe refusé » | Mauvais compte, ou Administrateur désactivé (Windows créé avant le 18/11) | Windows : `net user Administrateur P@ssw0rd /active:yes` dans la VM |
| « sudo a refusé le mot de passe » | Mot de passe du compte Linux différent | Le saisir dans le champ « Mot de passe » |
| « a échoué (code N) » | Erreur dans le script | Lire le journal affiché, ou celui de la VM |
