#!/bin/bash
# Publie la « Dernière version d'essai » sur GitHub (lancé par .github/workflows/version-essai.yml, pas à la main).
#
#   GH_TOKEN=… GITHUB_REPOSITORY=… GITHUB_SHA=… TAG=… bash tools/publier-essai.sh <dossier des fichiers>
#
# L'étiquette (tag) vise une copie du code SANS le dossier .github : GitHub interdit à un automatisme de publier un commit
# dont les automatismes diffèrent de ceux de la branche principale. Les archives « Source code » de la Release contiennent
# donc bien le code de cette version, à ce dossier près.
#
# Réalisé par Julien CHATILLON et François FERMENT.
set -euo pipefail
IN=$(cd "$1" && pwd)
cd "$(dirname "$0")/.."
VERSION=$(sed -n 's/^const PageVersion = "\([^ "]*\).*"$/\1/p' launcher/internal/serveur/integre.go)
URL="https://github.com/$GITHUB_REPOSITORY"
FILES="$URL/releases/download/$TAG"
NOTES=$(mktemp)
trap 'rm -f "$NOTES"' EXIT
{
  echo "**Version $VERSION**, fabriquée automatiquement à partir du [dernier envoi]($URL/commit/$GITHUB_SHA)."
  echo
  echo "> [!WARNING]"
  echo "> Version d'essai : elle a passé les contrôles automatiques, mais n'a pas forcément été essayée. Pour une version essayée, prenez une autre version de la [liste]($URL/releases)."
  echo
  echo "| Fichier | Pour quoi |"
  echo "|---|---|"
  echo "| [vmfactory-windows.zip]($FILES/vmfactory-windows.zip) | Lancer VM Factory sous Windows |"
  echo "| [vmfactory-linux.tar.gz]($FILES/vmfactory-linux.tar.gz) | Lancer VM Factory sous Linux |"
  echo "| [vmfactory-conteneur.sh]($FILES/vmfactory-conteneur.sh) | Facultatif : installer VM Factory dans un conteneur Proxmox |"
  echo
  echo "Un seul fichier suffit : celui de votre système. Extrayez-le, puis lancez le programme du dossier « VM Factory »."
  echo
  echo "Conteneur, dans le Shell du nœud Proxmox (pour une mise à jour, ajoutez \`--mettre-a-jour\` et le numéro du conteneur à la deuxième commande) :"
  echo '```bash'
  echo "wget -O /root/vmfactory-conteneur.sh $FILES/vmfactory-conteneur.sh"
  echo "bash /root/vmfactory-conteneur.sh"
  echo '```'
  echo "### Nouveautés de cet envoi"
  git log -1 --format=%B "$GITHUB_SHA"
  echo
  echo "### Empreintes SHA-256"
  echo '```'
  cat "$IN/SHA256SUMS"
  echo '```'
  echo "Réalisé par Julien CHATILLON et François FERMENT."
} > "$NOTES"
if [ "${VMF_NOTES:-}" ]; then cp "$NOTES" "$VMF_NOTES"; fi

tree=$(git ls-tree "$GITHUB_SHA" | awk -F '\t' '$2 != ".github"' | git mktree)
commit=$(git -c user.name="VM Factory" -c user.email="41898282+github-actions[bot]@users.noreply.github.com" \
  commit-tree "$tree" -m "VM Factory $VERSION (version d'essai), code de $GITHUB_SHA")

# L'ancienne Release n'est retirée qu'ici, une fois les nouveaux fichiers prêts
if gh release view "$TAG" -R "$GITHUB_REPOSITORY" >/dev/null 2>&1; then gh release delete "$TAG" -R "$GITHUB_REPOSITORY" --yes; fi
git push -q -f "https://x-access-token:$GH_TOKEN@github.com/$GITHUB_REPOSITORY" "$commit:refs/tags/$TAG"
gh release create "$TAG" -R "$GITHUB_REPOSITORY" --verify-tag --prerelease --latest=false \
  --title "Dernière version d'essai ($VERSION)" --notes-file "$NOTES" \
  "$IN/vmfactory-windows.zip" "$IN/vmfactory-linux.tar.gz" "$IN/vmfactory-conteneur.sh" "$IN/SHA256SUMS"
echo "Publiée : $URL/releases/tag/$TAG"
