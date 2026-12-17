#!/bin/bash
# Dernière étape : nettoyer pour obtenir un template léger, sans identité propre à la machine de build.
set -uxo pipefail

apt-get -y autoremove --purge || true
apt-get -y clean
rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# Chaque VM générera sa propre identité au premier démarrage
rm -f /etc/ssh/ssh_host_*
truncate -s 0 /etc/machine-id
rm -f /var/lib/dbus/machine-id
rm -f /var/lib/dhcp/* /var/lib/lab-init/* 2>/dev/null
find /var/log -type f -exec truncate -s 0 {} \;
rm -f /root/.bash_history /home/*/.bash_history
rm -f /etc/network/interfaces.d/* 2>/dev/null
rm -f /etc/NetworkManager/system-connections/* 2>/dev/null   # profils créés pendant la fabrication

# Remplir l'espace libre de zéros : la conversion en VMDK compressé supprimera ces blocs
dd if=/dev/zero of=/EMPTY bs=1M || true
rm -f /EMPTY
sync
