#!/bin/bash
# Applique une nouvelle version du projet (reçue sous forme de zip) sur le serveur, de façon sûre et traçable.
#
# Usage (depuis le dossier du projet) :  ./tools/deploy.sh ~/vmfactory.zip [fichier-message-de-commit]
# Tout premier déploiement (le serveur n'a pas encore ce script) :
#   cd ~/vmfactory && bash <(unzip -p ~/vmfactory.zip vmfactory/tools/deploy.sh) ~/vmfactory.zip
#
# Pourquoi ce script plutôt que « unzip -o » : unzip ne supprime jamais un fichier retiré du projet. Les fichiers
# périmés s'accumulaient alors sur le serveur sans que personne ne le voie. Ici, git sert de référence :
#   1. la nouvelle version est vérifiée (tools/verifier.sh) AVANT de toucher au serveur ;
#   2. on affiche les fichiers ajoutés, modifiés et supprimés, et on demande confirmation ;
#   3. les fichiers sont copiés, ceux qui ont disparu du zip sont supprimés (seulement des fichiers suivis par git :
#      les images publiées, les ISO, les certificats et config/vmfactory.toml ne sont jamais touchés) ;
#   4. le lanceur est recompilé s'il a changé, puis le catalogue est régénéré ;
#   5. avec un fichier message, la livraison est enregistrée dans git (commit) ; sinon, la commande à taper est affichée.
#
# Annuler AVANT le commit :  git reset --hard   puis   ./tools/build-launcher.sh && ./tools/vmfactory catalog
# Annuler APRÈS le commit : voir docs/MAINTENANCE.md, § « Annuler une livraison ».
set -euo pipefail
die() { echo "ERREUR : $*" >&2; exit 1; }

ZIP="${1:-}"
MSG="${2:-}"
[ -n "$ZIP" ] || die "usage : ./tools/deploy.sh chemin/vers/vmfactory.zip [fichier-message-de-commit]"
[ -f "$ZIP" ] || die "zip introuvable : $ZIP"
ZIP=$(realpath "$ZIP")
[ -z "$MSG" ] || { [ -f "$MSG" ] || die "fichier message introuvable : $MSG"; MSG=$(realpath "$MSG"); }
# Projet à mettre à jour : le dossier courant s'il s'agit du projet (cas du tout premier déploiement, où le script est lu
# directement dans le zip), sinon le projet qui contient ce script.
if [ -f ./tools/vmfactory ]; then ROOT=$(pwd); else ROOT=$(cd "$(dirname "$0")/.." && pwd); fi
cd "$ROOT"
command -v rsync >/dev/null || die "rsync manquant : sudo apt install rsync"
command -v unzip >/dev/null || die "unzip manquant : sudo apt install unzip"
[ -d .git ] || die "$ROOT n'est pas un dépôt git"

# Le serveur doit être « propre » : sinon on mélangerait des modifications faites à la main avec la livraison.
if [ -n "$(git status --porcelain)" ]; then
  git status --short
  die "des modifications ne sont pas enregistrées dans git (ci-dessus). Enregistrez-les (git add -A && git commit -m '...')
       ou annulez-les (git reset --hard) avant de déployer."
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
unzip -q "$ZIP" -d "$TMP"
NEW="$TMP/vmfactory"
[ -f "$NEW/tools/vmfactory" ] || die "le zip doit contenir un dossier « vmfactory/ » (avec tools/vmfactory dedans)"
find "$NEW" -name __pycache__ -prune -exec rm -rf {} +

echo "=== 1. Vérification de la nouvelle version (le serveur n'est pas encore modifié)"
V="$NEW/tools/verifier.sh"; [ -f "$V" ] || V="$ROOT/tools/verifier.sh"
bash "$V" "$NEW" || die "la nouvelle version ne passe pas la vérification : rien n'a été modifié sur le serveur."

echo; echo "=== 2. Changements"
# Fichiers suivis par git qui n'existent plus dans la nouvelle version : ils seront supprimés.
# Cas particulier : un fichier GÉNÉRÉ (ignoré par le nouveau .gitignore, par exemple server/www/scripts/ refait par
# « vmfactory catalog ») n'est que retiré de git : il reste sur le disque.
GONE=(); UNTRACK=()
while IFS= read -r -d '' f; do
  [ -e "$NEW/$f" ] || [ -L "$NEW/$f" ] && continue
  if git -c core.excludesFile="$NEW/.gitignore" check-ignore -q --no-index -- "$f"; then UNTRACK+=("$f"); else GONE+=("$f"); fi
done < <(git -c core.quotepath=off ls-files -z)
# Copie (essai à blanc) : liste ce qui serait ajouté ou modifié. Ne copie jamais les fichiers propres au serveur.
RSYNC=(rsync -a --checksum --exclude=/.git --exclude=/config/vmfactory.toml --exclude=/server/certs/ --exclude=__pycache__/
       --filter=':- .gitignore')
"${RSYNC[@]}" --dry-run --out-format='%n' "$NEW/" "$ROOT/" | grep -v '/$' > "$TMP/changed" || true
if [ ! -s "$TMP/changed" ] && [ ${#GONE[@]} = 0 ] && [ ${#UNTRACK[@]} = 0 ]; then echo "Aucun changement : le serveur est déjà à jour."; exit 0; fi
echo "Ajoutés ou modifiés ($(wc -l < "$TMP/changed")) :"; sed 's/^/  + /' "$TMP/changed"
if [ ${#GONE[@]} -gt 0 ]; then echo "Supprimés (${#GONE[@]}) :"; printf '  - %s\n' "${GONE[@]}"; fi
if [ ${#UNTRACK[@]} -gt 0 ]; then
  echo "Fichiers générés retirés de git, mais GARDÉS sur le disque (${#UNTRACK[@]}) :"; printf '  ~ %s\n' "${UNTRACK[@]}"
fi
echo
read -r -p "Appliquer ces changements ? [o/N] " rep
[[ "$rep" =~ ^[oOyY]$ ]] || die "annulé : rien n'a été modifié."

echo; echo "=== 3. Application"
"${RSYNC[@]}" "$NEW/" "$ROOT/"
for f in "${GONE[@]}"; do git rm -q -- "$f"; done
for f in "${UNTRACK[@]}"; do git rm -q --cached -- "$f"; done
git add -A
git status --short

echo; echo "=== 4. Lanceur et catalogue"
if git diff --cached --quiet -- launcher config/ca tools/build-launcher.sh; then
  echo "Lanceur inchangé : pas de recompilation (les élèves n'ont rien à retélécharger)."
else
  echo "Le lanceur a changé : recompilation (les élèves devront retélécharger le lanceur)."
  ./tools/build-launcher.sh
fi
./tools/vmfactory catalog

echo; echo "=== 5. Enregistrement dans git"
if [ -n "$MSG" ]; then
  git commit -q -F "$MSG"
  git log --stat -1 | head -n 40
  echo; echo "Livraison enregistrée. Pensez à supprimer le zip : rm $ZIP"
else
  echo "Relisez si besoin (git diff --cached --stat), puis enregistrez la livraison :"
  echo "  git commit            (ouvre un éditeur pour écrire le message)"
  echo "Pour tout annuler : git reset --hard && ./tools/vmfactory catalog"
  echo "  (et ./tools/build-launcher.sh si le lanceur vient d'être recompilé)"
  echo "Puis supprimez le zip : rm $ZIP"
fi
