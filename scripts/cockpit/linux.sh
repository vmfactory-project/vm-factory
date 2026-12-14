#!/bin/bash
# Cockpit : paquet de la distribution, socket activé, port 9090 ouvert dans firewalld (AlmaLinux).
# Relancé : rien n'est cassé (paquet déjà là, socket déjà actif).
set -euo pipefail
if command -v dnf >/dev/null 2>&1; then
  dnf -y install cockpit
else
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y cockpit
fi
systemctl enable --now cockpit.socket
if systemctl is-active --quiet firewalld; then
  firewall-cmd -q --permanent --add-service=cockpit
  firewall-cmd -q --reload
  echo "Pare-feu : port 9090 (cockpit) ouvert"
fi
systemctl is-active --quiet cockpit.socket || { echo "Cockpit ne démarre pas : journalctl -u cockpit.socket"; exit 1; }
ip=$(ip -4 -o route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
echo "Cockpit actif : https://${ip:-<adresse de la VM>}:9090"
