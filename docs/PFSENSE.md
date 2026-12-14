# pfSense CE

## 1. L'ISO
Téléchargez pfSense **CE** (AMD64, *ISO installer*) sur le site de Netgate (formulaire gratuit), décompressez le `.gz`, et placez le résultat dans
`isos/pfSense-CE-installer.iso`. Au moment de la rédaction, la dernière version CE est la **2.9.0** (20/08/2026, basée sur FreeBSD 16-CURRENT).

## 2. Comment le template est fabriqué
`builders/pfsense` démarre l'ISO dans QEMU puis **tape au clavier** dans l'installeur : accepter la licence → *Install* → clavier par défaut → *Auto (UFS)* →
disque entier → GPT → *Finish* → *Commit*. Après l'installation il accepte d'ouvrir un shell et y tape :
```
dhclient em0
fetch -o /tmp/pi.sh http://<serveur de Packer>/post-install.sh
sh /tmp/pi.sh http://<serveur de Packer>        # dépose config-base.xml et l'agent labinit.sh
poweroff
```
La carte réseau de construction est une **e1000** : dans pfSense elle s'appelle `em0`, et c'est le **même nom** sous VirtualBox (Intel 82540EM) et VMware (e1000).
C'est ce qui permet une seule image pour les deux : `em0` = WAN (NAT), `em1`/`em2`/`em3` = les trois réseaux internes.

Si l'enchaînement se décale (versions différentes, machine lente), lancez avec un écran (voir docs/PROXMOX.md §4), repérez l'écran où la saisie se perd,
puis ajustez `boot_wait_s` / `install_wait_s` dans `[build]` de `templates/pfsense/template.toml` ou les touches dans `builders/pfsense/build.pkr.hcl`.

## 3. Plan B : installer à la main dans VirtualBox, puis publier depuis le serveur (procédure validée le 05/11/2026)
Sur un PC avec VirtualBox (ex. le PC de test) :
1. Fichiers à déposer : sur le serveur, `mkdir -p server/www/pfbuild && cp templates/pfsense/post-install.sh templates/pfsense/config-base.xml agents/freebsd/labinit.sh server/www/pfbuild/`
   (le port 22 peut être fermé vers le serveur, le 443 suffit) ; sur le PC : `wget --no-check-certificate https://vmfactory.labo.internal/pfbuild/<fichier>`
   pour les trois, puis `python3 -m http.server 8000` dans ce dossier.
2. VM VirtualBox `pfsense-build` : FreeBSD 64 bits, 1 Go, 1 CPU, **EFI décoché**, disque VDI 10 Go **sur un contrôleur SATA (AHCI)**,
   carte 1 en **NAT, Intel PRO/1000 MT Desktop (82540EM)**.
3. Installeur : Accept → Install → clavier par défaut → **Auto (UFS) BIOS** → Entire Disk → GPT (MBR fonctionne aussi) → Finish → Commit → **Yes** (shell).
4. Le shell tourne sur le CD : il faut monter le disque installé. Clavier QWERTY (`/` = Maj+!, `:` = Maj+M, `.` = Maj+;).
   ```
   dhclient em0
   gpart show ada0                      # GPT : freebsd-ufs = ada0p2 ; MBR : ada0s1a
   mount /dev/ada0p2 /mnt && ls /mnt/cf/conf
   fetch -o /tmp/pi.sh http://<IP du PC>:8000/post-install.sh     # PAS 10.0.2.2 : VirtualBox 7 bloque l'accès à l'hôte par cette adresse
   sh /tmp/pi.sh http://<IP du PC>:8000                          # « post-install pfSense : OK »
   umount /mnt; poweroff
   ```
   Ne pas redémarrer la VM ensuite.
5. Sur le serveur : `scp "labo@<IP du PC>:VirtualBox\ Vms/pfsense-build/pfsense-build.vdi" ~/`, `sudo apt install -y qemu-utils` (une fois),
   `./tools/vmfactory publish pfsense --disk ~/pfsense-build.vdi`, vérifier `"agent": 2` dans le `meta.json` publié, puis supprimer
   le `.vdi`, `server/www/pfbuild` et la VM `pfsense-build`.

## 4. Fonctionnement au démarrage d'un labo
1. Le lanceur génère un `config.xml` complet (interfaces, adresses, règles, nom) et le place sur le CD `LABCFG`.
2. `labinit.sh` (installé dans `/usr/local/etc/rc.d/`) trouve le CD, calcule le hash du mot de passe administrateur (`php password_hash`), installe le `config.xml`, puis **redémarre une fois**.
3. Après ce redémarrage pfSense applique tout. Journal : `/var/log/labinit.log`.

### Modifications après la création (agent version 2)
Les images publiées avec `agent = 2` (template.toml) acceptent des **modifications ponctuelles** sans effacer les réglages faits à la main :
1. Le lanceur génère un script PHP (`patch.php`) qui ne change qu'une partie de la configuration, par les fonctions de pfSense
   (`config_set_path`, `write_config`, redémarrage du service concerné), et le met sur un CD avec `patch.env` (identifiant unique).
2. VirtualBox : le CD est changé VM allumée ; `labinit.sh` surveille le lecteur (toutes les 20 s) et exécute le script **une seule fois**.
   VMware : pfSense doit être éteint ; le script est exécuté au démarrage suivant.
3. Réponse sur le port série COM1 (fichier `labs/env-<hyperviseur>/status/<vm>.log` côté PC) : `VMF|PATCH|<id>|OK|…` ou `…|FAIL|…`,
   affichée à l'élève. Journal dans pfSense : `/var/log/labinit.log` ; sauvegarde avant modification : `/cf/conf/config.xml.pre-patch`.

Première modification : **relais DHCP** (bouton « Relais DHCP… » sous le tableau des interfaces). Une nouvelle modification = une mise à jour
du lanceur seulement (pas de nouvelle image). Un CD de modification ne contient pas `lab.env` : un pfSense à l'ancien agent l'ignore sans rien toucher.

Si votre version de pfSense n'exécute pas les scripts de `/usr/local/etc/rc.d/*.sh` au démarrage, ajoutez dans `templates/pfsense/config-base.xml`,
dans `<system>`, la ligne `<shellcmd>/usr/local/etc/rc.d/labinit.sh start</shellcmd>` (commande lancée au démarrage), et refabriquez.

## 5. Règles par défaut et accès
* Réseaux : `lan_server` = LAN de pfSense (règle anti-verrouillage), `lan_client`, `lan_dmz` ; toutes les interfaces ont une règle « tout autoriser » (point de départ pédagogique : les étudiants durcissent ensuite).
* Option **DMZ isolée** : la DMZ ne peut pas initier de connexions vers `lan_client` ni `lan_server`.
* **Zone DNS du labo** : si une VM a la fonctionnalité « Serveur DNS », le `config.xml` généré contient une *redirection de domaine* (Unbound) qui envoie la zone (ex. `labo.internal`) vers cette VM, plus deux options (`private-domain`, `domain-insecure`) pour qu'Unbound accepte des réponses en adresses privées. Vérification : interface web de pfSense, *Services > DNS Resolver > Domain Overrides* ; depuis une VM : `host debiancli3.labo.internal` (sans préciser de serveur). Non testé sur un vrai pfSense à la date d'écriture : si le résolveur ne démarre plus, supprimer le champ « Custom options » de cette page.
* NAT sortant automatique ; résolveur DNS (Unbound) actif : les VM l'utilisent comme DNS. Il transmet leurs requêtes aux serveurs `pfsense_dns` de `config/vmfactory.toml` (par défaut **86.54.11.1**, visibles dans *Système > Configuration générale*) ; avec `pfsense_dns = []`, il résout lui-même.
* Interface web : `https://10.10.10.1` **depuis une VM de `lan_server`** (le premier réseau du plan ; voir `config/vmfactory.toml`) (identifiant `admin`, mot de passe du template ou celui choisi pour le labo). SSH activé.
* Ajouter une règle ou un service par défaut : modifier le modèle dans `launcher/internal/plan/pfsense.go` puis recompiler le lanceur.
