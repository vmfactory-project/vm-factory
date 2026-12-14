# Défis, risques et checklist de premier lancement

> Document écrit **avant** les premiers tests réels. Le tableau du § 0 et la checklist du § 3 décrivent la mise en route
> initiale.

## 0. Ce qui a été vérifié… et ce qui ne l'a pas été

Le projet a été écrit dans un environnement **sans** Packer, QEMU/KVM, VirtualBox, VMware, PowerShell ni Windows.
Soyez donc au clair sur le niveau de confiance de chaque partie.

| Partie | État | Comment |
|---|---|---|
| Moteur de plan (IP, réseaux, DHCP par VM, redirection DNS, `lab.json`/`lab.env`, `config.xml` pfSense) | ✅ testé | tests automatiques Go + labos réels (VirtualBox et VMware) |
| Générateur de CD de config (ISO9660 + Joliet) | ✅ testé | relecture des structures ECMA-119, et lecture par les VM Debian et pfSense |
| Téléchargement (reprise, SHA256, cache, hash faux refusé) | ✅ testé | serveur de test ; refus réel d'un disque modifié |
| Création de VM **VirtualBox** et **VMware** (Debian, pfSense) | ✅ testé sur Linux | labos pfSense + 3 Debian, IP statiques, NAT, DMZ isolée |
| **Builds Packer Debian** (CLI et GUI) | ✅ testé | Linux Mint + KVM ; un disque, deux hyperviseurs |
| **pfSense** : installation automatique au clavier | ❌ ne fonctionne pas | plan B (`tools/pfsense-manual.sh`) validé ; à retenter sur Proxmox |
| pfSense : `config.xml`, agent, redémarrage, règles, DMZ isolée | ✅ testé | labo réel ; redirection DNS (zone `lab.local`) : à valider |
| Agent Linux (nom, IP statique/DHCP, mot de passe, fonctionnalités) | ✅ testé | DHCP, serveur web OK ; DNS : à valider avec la redirection |
| **Poste de travail Debian graphique** | ✅ testé | NetworkManager tenu à l'écart de `eth0` ; correctif à reconfirmer après reconstruction |
| **Lanceur sous Windows 11** (téléchargé en HTTPS, VirtualBox et VMware) | ✅ testé | labo pfSense + 3 Debian ; suppression d'un labo en cours d'exécution : à confirmer |
| Builds Windows, agent Windows, fonctionnalités PowerShell (dont Active Directory) | ❌ non testés | à la charge du deuxième collaborateur |
| Serveur Apache / certificat de l'établissement / lanceur compilé avec le CA embarqué | ✅ en service | srv-vmfactory (voir docs/SERVEUR-APACHE.md) |
| Proxmox (KVM imbriqué, build automatisé) | ❌ non testé | accès pas encore disponible |

→ **Attendez-vous à quelques ajustements au premier lancement**, surtout sur pfSense et Windows. La checklist du §3 les ordonne
du plus simple au plus risqué pour que chaque étape valide la précédente.

## 1. Les défis de conception (et comment ils sont traités)

### 1.1 Un seul disque pour deux hyperviseurs
*Défi* : le disque doit démarrer sans modification sur du matériel virtuel différent.
*Traitement* : on construit déjà sur le matériel commun (SATA, e1000/e1000e, BIOS). Linux garde en plus tous les pilotes de stockage
dans l'initramfs. *Reste à vérifier* : le pilote réseau d'**Intel 82540EM (VirtualBox)** dans Windows. Il est normalement livré avec Windows
(c'est la carte par défaut de VirtualBox pour Windows), mais confirmez-le au premier test. Si besoin, intégrez-le avec les Guest Additions.

### 1.2 Configurer chaque clone (IP, nom, services) sans outils invités
*Traitement* : CD `LABCFG` + agents. Le risque est dans les **détails de chaque OS** (voir pfSense et Windows ci-dessous).

### 1.3 pfSense (le plus fragile)
* L'installeur n'a pas de mode « réponses automatiques » : le builder **tape au clavier** dans ses écrans. Les temps d'attente et la
  succession des écrans peuvent varier d'une version à l'autre (pfSense CE 2.9 est très récent). → `--gui` pour voir, ajustez
  `boot_wait_s`/`install_wait_s` dans `[build]`. **Plan B** documenté (installation manuelle puis `publish --disk`).
* `config.xml` : généré avec une `<version>` ancienne ; pfSense doit le migrer au démarrage. À valider (interfaces, règles, mot de passe admin).
* L'agent est lancé par pfSense parmi les scripts tiers de `/usr/local/etc/rc.d/*.sh`. Si votre version ne les exécute pas, voir docs/PFSENSE.md.

### 1.4 Windows
* **Licences** : aucune ISO n'est téléchargée automatiquement. Les ISO d'évaluation expirent (90 jours client, 180 jours serveur) — voir docs/WINDOWS.md.
* **Windows 11 sur BIOS sans TPM** : contourné par `LabConfig` (clés de registre pendant l'installation). Fonctionne, mais c'est une configuration non supportée
  par Microsoft : certaines mises à jour de fonctionnalités peuvent la refuser.
* **sysprep** peut échouer (applications du Store mises à jour pendant la construction). Un nettoyage préventif est prévu (`cleanup.ps1`) ;
  sinon, le journal est dans `C:\Windows\System32\Sysprep\Panther\setupact.log`.
* **Active Directory** : la promotion et la jonction demandent plusieurs redémarrages et de l'attente (le client attend jusqu'à 15 min que le DC soit prêt).
  Le mot de passe administrateur doit respecter la complexité Windows, sinon `ad-ds` s'arrête avec un message clair.
* **Outils invités** (résolution d'écran, souris, presse-papiers) : facultatifs, à déposer dans `tools/guest-tools/` (docs/WINDOWS.md).

### 1.5 VMware
* *Segments LAN* (`pvn`) : c'est le moyen sans droit administrateur de créer des réseaux privés. Il est conçu pour VMware Workstation (désormais gratuit).
  Si une édition ne les accepte pas, la solution est de passer par les réseaux virtuels `vmnet` (administrateur requis) : décision à prendre au test.
* Noms `guestOS` (ex. `windows2022srvnext-64`) : une valeur inconnue provoque seulement un avertissement ; ajustez dans `template.toml`.
* Conversion du disque par `vmware-vdiskmanager -r … -t 0` : à vérifier sur la version installée en salle.
* Sur un hôte **Linux**, les anciens problèmes `libaio` (que vous aviez rencontrés) peuvent réapparaître côté poste étudiant ; on ne les traite pas dans l'image
  (ils sont liés à l'hôte). Notez la solution si elle revient (`disk.useAIO = "FALSE"` dans le `.vmx`).

### 1.6 VirtualBox sous Windows 11
Si **Hyper-V / WSL2 / Intégrité de la mémoire** est actif, VirtualBox fonctionne mais plus lentement. À signaler aux étudiants (guide étudiant).

### 1.7 Ressources du poste étudiant
Un labo complet (pfSense 1 Go + Server 4 Go + Windows 11 4 Go + Debian 1 Go) demande **≈ 10 Go de RAM libre** et **≈ 60–90 Go de disque** (disques dynamiques).
Le lanceur affiche la mémoire totale demandée ; prévoyez des PC de 16 Go minimum pour le labo complet, ou des labos réduits.

### 1.8 Build sous Proxmox
* **KVM imbriqué obligatoire** (CPU `host`). Sans lui : émulation, build 10 à 30 fois plus lent (Windows : plusieurs heures).
* Dimensionnement conseillé de la VM : 4 vCPU, 8 Go de RAM, 300 Go de disque (les builds s'accumulent dans `work/` ; nettoyez avec `vmfactory prune` et `rm -r work/*/anciens`).

### 1.9 Autres points
* **Debian 12** est maintenant en support LTS (jusqu'en 2028) ; Debian 13 est la version stable. Pour passer à 13 : changer `base_url` et le motif d'ISO dans les deux `template.toml`.
* **Macs Apple Silicon** : non pris en charge (images x86). Ils ne figurent pas dans votre public.
* **Programme non signé** : Windows SmartScreen affichera un avertissement. Solutions : signature de code, ou distribution via GPO/outil de déploiement de l'établissement.
* **Sécurité** : mots de passe par défaut connus des étudiants (normal en TP), ne jamais exposer ce serveur sur Internet. Sauvegardez `server/certs/` (clé privée du serveur : si elle est perdue, il faut redemander un certificat à l'établissement).
* **Changement d'IP du serveur** : sans conséquence si le lanceur pointe sur un *nom* (DNS ou fichier hosts). Le lanceur accepte aussi `--server <url>` pour viser un autre serveur sans recompiler.

## 2. Ce qui est déjà prêt pour la suite
* Ajouter un OS / une fonctionnalité = ajouter un dossier (docs/ADD-TEMPLATE.md).
* Les listes de fonctionnalités finales « à déterminer » : `features/` contient 6 exemples fonctionnels de référence.
* Plusieurs versions publiées en parallèle (`prune --keep N`), catalogue remplacé de façon atomique.

## 3. Checklist de premier lancement (dans cet ordre)

| # | Action | Résultat attendu | Si ça échoue |
|---|---|---|---|
| 1 | `vmfactory check` | tout `[OK]` sauf les ISO manquants | installer ce qui manque ; `/dev/kvm` : docs/PROXMOX.md |
| 2 | `vmfactory validate debian-cli` | `The configuration is valid.` | corriger la syntaxe signalée |
| 3 | `vmfactory build debian-cli --gui` (la première fois) | installation visible à l'écran, ~10-15 min, `Build OK` | SSH jamais joignable → regarder l'écran ; preseed mal lu ? |
| 4 | `vmfactory publish debian-cli` | `disk.vmdk` créé, `catalog.json` écrit | `qemu-img` manquant |
| 5 | **Test manuel** : importer `disk.vmdk` dans VirtualBox puis dans VMware (nouvelle VM, disque SATA existant) | Debian démarre, `eth0` présent, clavier AZERTY | pilotes de stockage ? voir §1.1 |
| 6 | Serveur : `sudo ./tools/setup-apache.sh`, `tools/build-launcher.sh` | `https://<serveur>/` répond, `catalog.json` visible | DNS, pare-feu 443, certificat (docs/SERVEUR-APACHE.md) |
| 7 | Sur un PC de test : lanceur `--dry-run` puis réel avec **1 seule VM Debian** | VM créée et démarrée, IP DHCP | lire le journal affiché ; `VBoxManage` introuvable ? |
| 8 | Labo **pfSense + Debian** (réseau interne, IP statique) | Debian a l'IP prévue, ping de pfSense `10.10.x.1` | |
| 9 | Builds `debian-gui`, puis `win-server-2025`, puis `win-11` | voir docs/WINDOWS.md | `--gui` pour regarder l'installation |
| 10 | `pfsense` : build, sinon plan B | pfSense démarre, interfaces `em0-em3` | docs/PFSENSE.md |
| 11 | Labo complet avec AD (`ad-ds` + `ad-join`) | le poste Windows 11 rejoint `lab.local` | `C:\ProgramData\LabInit\lab-init.log` dans chaque VM Windows |
| 12 | Répéter 7-11 avec **VMware** | idem | `.vmx`, réseaux `pvn` |

Journaux utiles *dans* les VM : Linux `/var/log/lab-init.log` · Windows `C:\ProgramData\LabInit\lab-init.log` · pfSense `/var/log/labinit.log`.
