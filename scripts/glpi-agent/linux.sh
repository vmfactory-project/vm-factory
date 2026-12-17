#!/bin/bash
# Agent GLPI : installeur officiel (dernière version publiée sur GitHub), serveur indiqué, inventaire envoyé tout de suite.
# Relancé : réinstallé avec la dernière version et le serveur demandé. Debian (apt) ou AlmaLinux / Red Hat (dnf).
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
SRV="${VMF_P_SERVER:-}"
[ -n "$SRV" ] || { echo "Indiquez l'adresse du serveur GLPI (paramètre « Adresse du serveur GLPI »)"; exit 1; }
case "$SRV" in http://*|https://*) ;; *) SRV="http://$SRV" ;; esac
case "$SRV" in */) ;; *) SRV="$SRV/" ;; esac
if command -v dnf >/dev/null 2>&1; then
  # perl et les modules dont l'agent a besoin ; EPEL complète ce que la distribution ne fournit pas
  dnf -y install epel-release || true
  dnf -y install perl curl
else
  apt-get update
  apt-get install -y perl curl
fi
VER=$(curl -fsSL https://api.github.com/repos/glpi-project/glpi-agent/releases/latest | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1)
[ -n "$VER" ] || { echo "Impossible de connaître la dernière version de l'agent GLPI (accès Internet ?)"; exit 1; }
echo "Agent GLPI $VER, serveur $SRV"
tmp=$(mktemp -d -p /var/tmp glpi-agent.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL --retry 3 -o "$tmp/installer.pl" "https://github.com/glpi-project/glpi-agent/releases/download/$VER/glpi-agent-$VER-linux-installer.pl"
action=--install
command -v glpi-agent >/dev/null 2>&1 && action=--reinstall
perl "$tmp/installer.pl" "$action" --server="$SRV" --runnow --no-question
command -v glpi-agent >/dev/null 2>&1 || { echo "L'agent GLPI n'est pas installé"; exit 1; }
glpi-agent --version
