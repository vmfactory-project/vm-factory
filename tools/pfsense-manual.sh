#!/bin/bash
# Plan B pfSense : installation MANUELLE sous QEMU, avec le même matériel que les autres builds
# (q35, disque SATA, carte e1000 -> em0). Une fenêtre s'ouvre ; suivez docs/PFSENSE.md §3.
# Ensuite : ./tools/vmfactory publish pfsense --disk work/pfsense-manual/disk.qcow2
set -euo pipefail
cd "$(dirname "$0")/.."
ISO=isos/pfSense-CE-installer.iso
W=work/pfsense-manual
PORT=8099
[ -f "$ISO" ] || { echo "ISO introuvable : $ISO (voir docs/PFSENSE.md §1)"; exit 1; }

mkdir -p "$W/http"
cp templates/pfsense/post-install.sh templates/pfsense/config-base.xml "$W/http/"
cp agents/freebsd/labinit.sh "$W/http/"
rm -f "$W/disk.qcow2"
qemu-img create -f qcow2 "$W/disk.qcow2" 10G >/dev/null

# Mini serveur web : dans la VM, l'hôte est joignable à l'adresse 10.0.2.2
(cd "$W/http" && exec python3 -m http.server "$PORT" --bind 127.0.0.1 >/dev/null 2>&1) &
SRV=$!
trap 'kill $SRV 2>/dev/null || true' EXIT

cat <<EOF

=== Dans l'installeur pfSense ===
 1. Accepter la licence, puis « Install »
 2. Clavier : laisser par défaut (ou French), « Continue »
 3. Partitionnement : choisir « Auto (UFS) »  (PAS ZFS, qui est proposé par défaut)
 4. Disque entier, schéma GPT, « Finish », « Commit »
 5. En fin d'installation : « Would you like to open a shell... » -> YES
 6. Dans le shell, tapez ces trois lignes (une par une) :
      dhclient em0
      fetch -o /tmp/pi.sh http://10.0.2.2:$PORT/post-install.sh
      sh /tmp/pi.sh http://10.0.2.2:$PORT
    Vous devez lire « post-install pfSense : OK ». Puis :  poweroff
 La fenêtre QEMU se ferme à l'extinction.
EOF

qemu-system-x86_64 -machine q35,accel=kvm -cpu host -m 1024 -smp 2 \
  -drive file="$W/disk.qcow2",if=ide,format=qcow2 \
  -cdrom "$ISO" -boot order=d \
  -nic user,model=e1000 -vga std -display gtk

echo
echo "Installation terminée. Étape suivante :"
echo "  ./tools/vmfactory publish pfsense --disk $W/disk.qcow2"
