#!/bin/bash
# Verifie, SANS demarrer la VM, qu'un disque Windows contient bien l'agent LabInit et sysprep.
# Usage : sudo bash tools/check-disk.sh "chemin/du/disque.vmdk"
# Le disque est ouvert en LECTURE SEULE : il n'est pas modifie.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Lancez la commande avec sudo."; exit 1; }
D="${1:?Usage : sudo bash tools/check-disk.sh disque.vmdk}"
[ -f "$D" ] || { echo "Fichier introuvable : $D"; exit 1; }
modprobe nbd max_part=16
NBD=/dev/nbd0
M=$(mktemp -d)
cleanup() { umount "$M" 2>/dev/null || true; qemu-nbd -d "$NBD" >/dev/null 2>&1 || true; rmdir "$M" 2>/dev/null || true; }
trap cleanup EXIT
qemu-nbd -r -c "$NBD" "$D"
sleep 2
FOUND=""
for p in "${NBD}"p*; do
  [ -b "$p" ] || continue
  if mount -o ro -t ntfs3 "$p" "$M" 2>/dev/null || mount -o ro -t ntfs-3g "$p" "$M" 2>/dev/null; then
    if [ -d "$M/Windows/System32" ]; then FOUND="$p"; break; fi
    umount "$M"
  fi
done
[ -n "$FOUND" ] || { echo "Partition Windows introuvable dans ce disque."; exit 2; }
echo "Disque : $D"
echo "Partition Windows : $FOUND"
ok=1
chk() { if [ -e "$M/$1" ]; then echo "  [OK]     $2"; else echo "  [ABSENT] $2"; ok=0; fi; }
chk "Windows/System32/Sysprep/sysprep.exe"   "sysprep.exe present"
chk "ProgramData/LabInit/lab-init.ps1"       "agent LabInit installe"
chk "Windows/System32/Tasks/LabInit"         "tache planifiee LabInit"
chk "Windows/Temp/prepare-model.log"         "PREPARER a bien ete lance (journal)"
# agent a jour (code 2 = pas de nouvel essai ; journal en UTF-8) : sinon l'image embarque l'ancien agent
if grep -q "code 2" "$M/ProgramData/LabInit/lab-init.ps1" 2>/dev/null; then echo "  [OK]     agent LabInit a jour (code 2)"
else echo "  [ABSENT] agent LabInit a jour (code 2) : refaire le CD d'outils avec le depot a jour"; ok=0; fi
echo
if [ "$ok" = 1 ]; then echo "RESULTAT : disque pret a etre publie."; else echo "RESULTAT : NE PAS PUBLIER (voir [ABSENT])."; fi
