# Maintenir VM Factory (sans dépendre d'une IA)

Ce document décrit les gestes de maintenance, du plus courant au plus rare. Toutes les commandes se lancent **sur le
serveur** (`ssh labo@192.0.2.10`, par le VPN), dans `~/vmfactory`.

Le dépôt **git du serveur est la référence** : chaque livraison y est enregistrée (commit), avec ce qui a changé et
pourquoi. `git log` raconte l'histoire du projet ; `git show <commit>` montre une livraison en détail.

---

## 1. Vérifier le projet

```bash
./tools/verifier.sh
```

Ne modifie rien. Vérifie la syntaxe des scripts, relit tous les `template.toml`, `feature.toml` et `script.toml` (avec les
mêmes règles que `vmfactory catalog`), compile le lanceur pour Linux et Windows et lance ses tests automatiques.
Résultat attendu : `RÉSULTAT : tout est bon`. Une ligne `[ÉCHEC]` indique le fichier et l'erreur.

À lancer **après toute modification faite à la main**, avant de l'enregistrer dans git.

## 2. Appliquer une nouvelle version reçue en zip

Le zip contient un dossier `vmfactory/` (par exemple préparé sur un autre PC ou avec une IA).

1. Depuis le PC où se trouve le zip :
   ```bash
   scp ~/Téléchargements/vmfactory.zip labo@192.0.2.10:~
   ```
2. Sur le serveur :
   ```bash
   cd ~/vmfactory
   ./tools/deploy.sh ~/vmfactory.zip
   ```
   Le script :
   - vérifie la nouvelle version **avant** de toucher au serveur (s'il y a une erreur, rien n'est modifié) ;
   - affiche les fichiers ajoutés, modifiés et **supprimés**, puis demande confirmation ;
   - recompile le lanceur **seulement** s'il a changé, puis régénère le catalogue ;
   - ne touche jamais aux images publiées, aux ISO, aux certificats ni à `config/vmfactory.toml`.
3. Enregistrer la livraison dans git : `git commit` (un éditeur s'ouvre ; première ligne = résumé, puis le détail).
   Variante : si un message de commit est fourni dans un fichier, `./tools/deploy.sh ~/vmfactory.zip ~/message.txt`
   fait le commit tout seul.
4. Supprimer le zip : `rm ~/vmfactory.zip`.

**Sur les PC des élèves**, seulement si le lanceur a été recompilé :
- Linux : `rm -f vmfactory-linux-amd64*`, puis `wget https://vmfactory.labo.internal/launcher/vmfactory-linux-amd64`,
  `chmod +x vmfactory-linux-amd64`, et lancer ;
- Windows : retélécharger l'exe (un bandeau orange l'indique de toute façon dans l'ancien lanceur).

Un script de la partie 4 qui seul change n'a pas besoin du lanceur : le catalogue suffit, et la partie 4 propose
« Mettre à jour ».

## 3. Modifier un fichier directement sur le serveur

Pour une petite correction (un texte, un script de la partie 4) :

```bash
nano scripts/glpi/linux.sh               # modifier ; penser à augmenter « version » dans script.toml
./tools/verifier.sh
./tools/vmfactory catalog
git add -A && git commit -m "GLPI 1.3 : explication de la modification"
```

Si le code du lanceur (`launcher/`) a changé : `./tools/build-launcher.sh` avant `catalog`.

Règles à respecter :
- tout nouveau texte de l'interface doit avoir sa traduction anglaise (`DICT` dans `launcher/internal/ui/web/index.html`) :
  **changer un texte français, même d'une virgule, oblige à changer aussi sa clé dans `DICT`** ;
- un fichier de la partie Windows (`builders/windows`, `templates/win-*`, `agents/windows`, `features/*/windows.ps1`)
  ne se modifie qu'après une entrée dans `CHANGES-WINDOWS.md`.

## 4. Annuler une livraison

```bash
git log --oneline -5                      # repérer la livraison à annuler
git revert <commit>                       # crée un commit qui défait exactement cette livraison
./tools/build-launcher.sh                 # seulement si la livraison touchait le lanceur
./tools/vmfactory catalog
```

`git revert` garde l'historique (on voit qu'il y a eu une annulation). Avant le commit d'une livraison, `git reset --hard`
suffit à tout annuler.

## 5. Tâches périodiques

| Quand | Quoi | Comment |
|---|---|---|
| Rentrée et février | Republier les images Windows (évaluation de 180 jours) | procédure enseignant, « Maintenance courante » |
| Quand le disque se remplit | Supprimer les anciennes versions publiées et les anciens builds | `./tools/vmfactory prune --keep 2` ; `ls work/*/` puis `rm -r` des vieux dossiers |
| Avant un changement important | Instantané Proxmox de la VM serveur | interface Proxmox |
| Renouvellement du certificat | Remplacer le certificat Apache | `docs/SERVEUR-APACHE.md` |
| Changement de certificat racine de l'établissement | Nouveau `.crt` dans `config/ca/`, puis recompiler le lanceur | `./tools/build-launcher.sh && ./tools/vmfactory catalog` |

Commandes longues (`build`, `publish`) : **toujours dans tmux**, une commande à la fois. Après un `publish`, le
`sha256` indiqué dans `meta.json` doit être celui du `disk.vmdk` (`sha256sum`).

## 6. Outils nécessaires sur le serveur

Installés par `sudo ./tools/setup-build-host.sh` : Python 3.11+, Go (paquet `golang-go`), QEMU, Packer, git, rsync,
unzip, tmux. Apache est installé par `sudo ./tools/setup-apache.sh`. Le projet n'utilise **aucune bibliothèque externe** :
ni pip, ni modules Go à télécharger.

Seule exception : la reconstruction des PDF (`docs/guide-etudiant/`, `docs/procedure-enseignant/`, voir leur `README.md`),
qui demande les modules Python markdown, playwright, pypdf et reportlab. Elle peut se faire sur n'importe quel PC.
