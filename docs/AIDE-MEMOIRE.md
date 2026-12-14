# Aide-mémoire des commandes (machine Linux du professeur)

Toutes les commandes se lancent **sur le serveur** (`ssh labo@192.0.2.10`, par le VPN), depuis le dossier du projet :
`cd ~/vmfactory`. Les commandes longues (build, publish) se lancent **dans tmux**.

## 1. Le serveur HTTPS (Apache)
| But | Commande |
|---|---|
| Voir s'il tourne (`active (running)` = oui) | `systemctl status apache2` |
| Le redémarrer | `sudo systemctl restart apache2` |
| Voir ses journaux | `sudo tail -n 30 /var/log/apache2/vmfactory-error.log` |
| Tester qu'il répond | `curl -s --cacert config/ca/Labo-CA.crt https://vmfactory.labo.internal/catalog.json \| head -c 300` |

Il redémarre seul avec la machine. Détails (certificat, configuration) : `docs/SERVEUR-APACHE.md`.

## 1 bis. Mettre à jour le projet et vérifier
| But | Commande |
|---|---|
| Appliquer une nouvelle version reçue en zip | `./tools/deploy.sh ~/vmfactory.zip` (voir `docs/MAINTENANCE.md`) |
| Vérifier le projet (tests, scripts, `.toml`) | `./tools/verifier.sh` |
| Voir ce qui a changé | `git status` · `git log --oneline -10` · `git show --stat` |
| Revenir à la version précédente | voir `docs/MAINTENANCE.md`, § « Annuler une livraison » |

## 2. Fabriquer et publier un template
| But | Commande |
|---|---|
| Vérifier les outils | `./tools/vmfactory check` |
| Construire (`--gui` pour voir l'installation) | `./tools/vmfactory build debian-cli` |
| Publier (VMDK + catalogue) | `./tools/vmfactory publish debian-cli` |
| pfSense (installation manuelle) | `./tools/pfsense-manual.sh` puis `./tools/vmfactory publish pfsense --disk work/pfsense-manual/disk.qcow2` |
| Régénérer le catalogue | `./tools/vmfactory catalog` |
| Lister ce qui est publié | `./tools/vmfactory list` |

⚠ Ne jamais démarrer une VM directement sur un fichier de `server/www/templates/` (copier d'abord).

## 3. Le lanceur
| But | Commande |
|---|---|
| Recompiler (après changement du code ou du certificat) | `./tools/build-launcher.sh` → `server/www/launcher/` |
| Lancer (Linux, serveur HTTPS intégré) | `server/www/launcher/vmfactory-linux-amd64` |
| Simulation, sans rien créer | `server/www/launcher/vmfactory-linux-amd64 --dry-run` |
| Changer de certificat de l'établissement | déposer le nouveau `.crt` dans `config/ca/`, puis recompiler |

Windows : `vmfactory-windows-amd64.exe`, téléchargeable sur `https://vmfactory.labo.internal`.
L'adresse `http://127.0.0.1:<port>/#…` de la page du lanceur est **normale** : c'est la liaison locale navigateur ↔ lanceur.

## 4. Vérifications dans les VM
* Linux : `cat /var/log/lab-init.log` · `ip -br a` · `hostname`
* pfSense : menu de la console, option 8 (Shell), puis `cat /var/log/labinit.log`
* Windows : `C:\ProgramData\LabInit\lab-init.log`
