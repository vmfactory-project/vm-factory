#!/bin/bash
# Docker (paquets docker.io et docker-compose de Debian), compte de la VM ajouté au groupe docker.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y docker.io
apt-get install -y docker-compose || echo "AVERTISSEMENT : docker-compose indisponible dans les dépôts"
systemctl enable --now docker
u="${SUDO_USER:-}"
if [ -n "$u" ] && [ "$u" != root ]; then usermod -aG docker "$u"; echo "Compte $u ajouté au groupe docker"; fi
docker info >/dev/null
docker --version
docker compose version 2>/dev/null || docker-compose version 2>/dev/null || true
