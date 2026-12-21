#!/bin/bash
# Fabrique le paquet d'installation du conteneur VM Factory (étape 2f), SUR VOTRE PC (Linux, Go installé).
#
#   bash tools/proxmox/paquet-conteneur.sh
#
# Résultat : paquets/vmfactory-conteneur-<version>.sh, un seul fichier qui contient le script d'installation,
# le serveur VM Factory compilé pour Linux (amd64) et les fichiers du CD d'outils des modèles. Copiez-le sur un
# nœud Proxmox sous un nom fixe (ex. scp paquets/vmfactory-conteneur-<version>.sh root@192.0.2.10:/root/vmfactory-conteneur.sh),
# puis lancez-le en root :
#   bash /root/vmfactory-conteneur.sh   (mise à jour : --mettre-a-jour <numéro du conteneur>).
# Le paquet ne contient aucune donnée de votre PC : ni compte, ni serveur, ni jeton.
#
# Réalisé par Julien CHATILLON et François FERMENT.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"
command -v go >/dev/null || { echo "ÉCHEC : Go n'est pas installé sur ce PC (https://go.dev/dl/)." >&2; exit 1; }

VERSION=$(sed -n 's/^const PageVersion = "\(.*\)"$/\1/p' launcher/internal/serveur/integre.go)
TAG=${VERSION%% *}
[ -n "$TAG" ] || { echo "ÉCHEC : version introuvable dans launcher/internal/serveur/integre.go (PageVersion)" >&2; exit 1; }

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$TMP/charge/projet/tools/model" "$TMP/charge/projet/agents/linux"

echo "Compilation du serveur VM Factory $VERSION pour Linux (amd64)…"
(cd launcher && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$TMP/charge/vmf-serveur" ./cmd/vmf-serveur)

# Fichiers du CD d'outils des modèles (même liste que launcher/internal/serveur/modeles.go)
cp tools/model/preparer.sh "$TMP/charge/projet/tools/model/"
cp agents/linux/lab-init.sh agents/linux/lab-init-early.service agents/linux/lab-init-late.service "$TMP/charge/projet/agents/linux/"
echo "$VERSION" > "$TMP/charge/VERSION"

mkdir -p paquets
OUT="paquets/vmfactory-conteneur-$TAG.sh"
{
  cat tools/proxmox/installer-conteneur.sh
  echo "__CHARGE_UTILE__"
  tar -C "$TMP/charge" --owner=0 --group=0 -czf - .
} > "$OUT"
chmod 755 "$OUT"

echo
echo "Paquet prêt : $ROOT/$OUT ($(du -h "$OUT" | cut -f1))"
echo "Empreinte SHA-256 : $(sha256sum "$OUT" | cut -d' ' -f1)"
echo "Suite : copiez-le sur un nœud Proxmox sous un nom fixe (il remplace le précédent) :"
echo "  scp $OUT root@<adresse du nœud>:/root/vmfactory-conteneur.sh"
echo "puis, sur le nœud, en root : installation"
echo "  bash /root/vmfactory-conteneur.sh"
echo "ou mise à jour d'un conteneur déjà installé (ex. numéro 666)"
echo "  bash /root/vmfactory-conteneur.sh --mettre-a-jour 666"
