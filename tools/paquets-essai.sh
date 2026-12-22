#!/bin/bash
# Fabrique les fichiers à télécharger de la « Dernière version d'essai » (lancé par GitHub à chaque envoi sur la branche v2,
# voir .github/workflows/version-essai.yml ; peut aussi être lancé à la main).
#
#   bash tools/paquets-essai.sh <dossier de sortie>
#
# Résultat, toujours sous les mêmes noms pour que les liens ne changent jamais :
#   vmfactory-linux.tar.gz, vmfactory-windows.zip   le lanceur (dossier « VM Factory » à extraire)
#   vmfactory-conteneur.sh                          l'installation ou la mise à jour du conteneur Proxmox
#   SHA256SUMS                                      empreintes des trois fichiers
#
# Réalisé par Julien CHATILLON et François FERMENT.
set -euo pipefail
[ $# = 1 ] || { echo "Usage : bash tools/paquets-essai.sh <dossier de sortie>" >&2; exit 2; }
mkdir -p "$1"; OUT=$(cd "$1" && pwd)
cd "$(dirname "$0")/.."
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

OUT="$TMP/bin" bash tools/build-launcher.sh
mkdir -p "$TMP/linux/VM Factory" "$TMP/windows/VM Factory"
install -m 755 "$TMP/bin/vmfactory-linux-amd64" "$TMP/linux/VM Factory/vmfactory"
cp "$TMP/bin/vmfactory-windows-amd64.exe" "$TMP/windows/VM Factory/vmfactory.exe"
rm -f "$OUT"/vmfactory-linux.tar.gz "$OUT"/vmfactory-windows.zip
tar -C "$TMP/linux" --owner=0 --group=0 -czf "$OUT/vmfactory-linux.tar.gz" "VM Factory"
(cd "$TMP/windows" && zip -qr "$OUT/vmfactory-windows.zip" "VM Factory")

bash tools/proxmox/paquet-conteneur.sh
TAG=$(sed -n 's/^const PageVersion = "\([^ "]*\).*"$/\1/p' launcher/internal/serveur/integre.go)
install -m 755 "paquets/vmfactory-conteneur-$TAG.sh" "$OUT/vmfactory-conteneur.sh"
(cd "$OUT" && sha256sum vmfactory-linux.tar.gz vmfactory-windows.zip vmfactory-conteneur.sh > SHA256SUMS)
echo; echo "Version $TAG prête dans $OUT :"; cat "$OUT/SHA256SUMS"
