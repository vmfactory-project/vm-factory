#!/bin/bash
# Prépare une VM Debian 12/13 (ou Ubuntu) pour fabriquer les templates ET servir les fichiers.
# À lancer en root :  sudo ./tools/setup-build-host.sh
# (Sur ce PC, le lanceur lit directement server/www : « Source des images » > « Sur ce PC ». Pour d'autres PC du
# réseau : cd server/www && python3 -m http.server 8080 --bind 0.0.0.0, puis « Serveur existant » sur ces PC.)
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Lancez ce script avec sudo."; exit 1; }

apt-get update
apt-get install -y qemu-system-x86 qemu-utils xorriso python3 curl gnupg ca-certificates openssl golang-go git unzip rsync tmux

if ! command -v packer >/dev/null; then
  curl -fsSL https://apt.releases.hashicorp.com/gpg | gpg --dearmor -o /usr/share/keyrings/hashicorp.gpg
  # Linux Mint/Ubuntu : le dépôt HashiCorp attend le nom de code Ubuntu (UBUNTU_CODENAME), pas celui de Mint
  codename=$(. /etc/os-release && echo "${UBUNTU_CODENAME:-${VERSION_CODENAME}}")
  echo "deb [signed-by=/usr/share/keyrings/hashicorp.gpg] https://apt.releases.hashicorp.com ${codename} main" > /etc/apt/sources.list.d/hashicorp.list
  apt-get update && apt-get install -y packer
fi

# Accès au matériel de virtualisation pour l'utilisateur qui a lancé sudo
if [ -n "${SUDO_USER:-}" ]; then usermod -aG kvm "$SUDO_USER"; fi

echo
if [ -e /dev/kvm ]; then echo "[OK] /dev/kvm présent : les builds seront rapides."
else echo "[!!] /dev/kvm ABSENT : activez la virtualisation imbriquée (dans Proxmox : type de processeur « host » pour cette VM)."; fi
echo "Reconnectez-vous (groupe kvm), puis : ./tools/vmfactory check"
