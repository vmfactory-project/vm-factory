#!/bin/bash
# Remplace l'agent lab-init.ps1 DANS un disque modele Windows deja prepare (sans refaire sysprep).
# Usage : sudo bash tools/patch-agent.sh "chemin/du/disque-modele.vmdk"
# A utiliser sur le disque de la VM modele (VM eteinte, jamais redemarree apres sysprep), puis republier.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Lancez la commande avec sudo."; exit 1; }
D="${1:?Usage : sudo bash tools/patch-agent.sh disque.vmdk}"
[ -f "$D" ] || { echo "Fichier introuvable : $D"; exit 1; }
SRC="$(cd "$(dirname "$0")/.." && pwd)/agents/windows/lab-init.ps1"
[ -f "$SRC" ] || { echo "Agent introuvable : $SRC"; exit 1; }
modprobe nbd max_part=16
NBD=/dev/nbd0
M=$(mktemp -d)
cleanup() { umount "$M" 2>/dev/null || true; qemu-nbd -d "$NBD" >/dev/null 2>&1 || true; rmdir "$M" 2>/dev/null || true; }
trap cleanup EXIT
qemu-nbd -c "$NBD" "$D"
sleep 2
FOUND=""
for p in "${NBD}"p*; do
  [ -b "$p" ] || continue
  if mount -t ntfs-3g "$p" "$M" 2>/dev/null; then
    if [ -d "$M/Windows/System32" ] && [ -d "$M/ProgramData/LabInit" ]; then FOUND="$p"; break; fi
    umount "$M"
  fi
done
[ -n "$FOUND" ] || { echo "Partition Windows avec l'agent introuvable (ou disque verrouille)."; exit 2; }
cp "$SRC" "$M/ProgramData/LabInit/lab-init.ps1"
sync
echo "Agent remplace dans : $D ($FOUND)"
grep -c "CurrentVersion.Setup.State" "$M/ProgramData/LabInit/lab-init.ps1" | sed 's/^/Lignes corrigees presentes : /'
