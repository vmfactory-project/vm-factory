#!/bin/bash
# Crée sur Proxmox l'environnement de test de VM Factory (à lancer EN ROOT SUR L'HÔTE PROXMOX) :
#   - vmfactory-srv  : serveur de déploiement (Debian, Apache ; peut aussi fabriquer les images)
#   - lf-eleve-linux  : PC d'élève simulé sous Linux Mint (VirtualBox/VMware + lanceur)
#   - lf-eleve-win    : PC d'élève simulé sous Windows 11 (VirtualBox/VMware + lanceur)
# Les VM sont seulement CRÉÉES (rien n'est démarré, rien n'est supprimé) ; l'installation des systèmes se fait
# ensuite depuis la console noVNC. Voir docs/PROXMOX.md, partie « Environnement de test ».
#
# Usage : ./create-test-env.sh            -> affiche les commandes sans rien faire (simulation)
#         ./create-test-env.sh --apply    -> crée les VM
set -euo pipefail

# ---------------------------------------------------------------- à adapter
STORAGE=${STORAGE:-local-lvm}          # stockage des disques (pvesm status)
ISO_STORE=${ISO_STORE:-local}          # stockage des ISO
BRIDGE=${BRIDGE:-vmbr0}                # pont réseau (doit donner accès à Internet)
VMID_SRV=${VMID_SRV:-9100}
VMID_LIN=${VMID_LIN:-9101}
VMID_WIN=${VMID_WIN:-9102}
ISO_DEBIAN=${ISO_DEBIAN:-debian-12.12.0-amd64-netinst.iso}
ISO_MINT=${ISO_MINT:-linuxmint-22.2-cinnamon-64bit.iso}
ISO_WIN=${ISO_WIN:-Win11_25H2_French_x64.iso}
CREATE_WIN=${CREATE_WIN:-1}            # 0 = pas de PC Windows
# Ressources : un PC d'élève doit pouvoir faire tourner pfSense (1 Go) + Windows Server (4 Go) + Windows 11 (4 Go)
SRV_CORES=4;  SRV_MEM=8192;   SRV_DISK=300   # 300 Go : images publiées + builds ; 150 Go suffisent sans builds
LIN_CORES=8;  LIN_MEM=16384;  LIN_DISK=250
WIN_CORES=8;  WIN_MEM=20480;  WIN_DISK=250
# --------------------------------------------------------------------------

APPLY=0; [ "${1:-}" = "--apply" ] && APPLY=1
run() { echo "+ $*"; [ "$APPLY" = 1 ] && "$@"; return 0; }
die() { echo "ERREUR : $*" >&2; exit 1; }

command -v qm >/dev/null || die "à lancer sur l'hôte Proxmox (commande qm introuvable)"
# Virtualisation imbriquée : indispensable (VirtualBox dans les PC d'élèves, QEMU/KVM pour les builds)
nested=$(cat /sys/module/kvm_intel/parameters/nested 2>/dev/null || cat /sys/module/kvm_amd/parameters/nested 2>/dev/null || echo "?")
case "$nested" in
  Y|1) echo "Virtualisation imbriquée : activée" ;;
  *) die "virtualisation imbriquée désactivée ($nested). Intel : echo 'options kvm_intel nested=Y' > /etc/modprobe.d/kvm-nested.conf ; AMD : options kvm_amd nested=1 ; puis redémarrer l'hôte" ;;
esac
for id in $VMID_SRV $VMID_LIN $( [ "$CREATE_WIN" = 1 ] && echo $VMID_WIN ); do
  qm status "$id" >/dev/null 2>&1 && die "le numéro de VM $id est déjà pris (changez VMID_SRV / VMID_LIN / VMID_WIN)"
done
for iso in "$ISO_DEBIAN" "$ISO_MINT" $( [ "$CREATE_WIN" = 1 ] && echo "$ISO_WIN" ); do
  pvesm list "$ISO_STORE" --content iso 2>/dev/null | grep -q "iso/$iso" || echo "AVERTISSEMENT : ISO $ISO_STORE:iso/$iso introuvable (téléversez-la, ou corrigez le nom en tête du script)"
done

# Points communs : CPU « host » (VT-x/AMD-V visible dans la VM), pas de ballooning (la RAM doit rester disponible
# pour les VM imbriquées), agent QEMU.
COMMON=(--cpu host --balloon 0 --agent 1 --onboot 0)

echo "== Serveur de déploiement ($VMID_SRV)"
run qm create "$VMID_SRV" --name vmfactory-srv --ostype l26 --machine q35 "${COMMON[@]}" \
  --cores $SRV_CORES --memory $SRV_MEM --scsihw virtio-scsi-single \
  --scsi0 "$STORAGE:$SRV_DISK,discard=on,iothread=1" --net0 "virtio,bridge=$BRIDGE" \
  --ide2 "$ISO_STORE:iso/$ISO_DEBIAN,media=cdrom" --boot "order=scsi0;ide2" --vga std

echo "== PC d'élève Linux ($VMID_LIN)"
run qm create "$VMID_LIN" --name lf-eleve-linux --ostype l26 --machine q35 "${COMMON[@]}" \
  --cores $LIN_CORES --memory $LIN_MEM --scsihw virtio-scsi-single \
  --scsi0 "$STORAGE:$LIN_DISK,discard=on,iothread=1" --net0 "virtio,bridge=$BRIDGE" \
  --ide2 "$ISO_STORE:iso/$ISO_MINT,media=cdrom" --boot "order=scsi0;ide2" --vga std

if [ "$CREATE_WIN" = 1 ]; then
  echo "== PC d'élève Windows 11 ($VMID_WIN)"
  # Windows 11 : UEFI + TPM 2.0 virtuel. Disque SATA et carte e1000 : pilotes inclus dans Windows (pas d'ISO VirtIO).
  run qm create "$VMID_WIN" --name lf-eleve-win --ostype win11 --machine q35 "${COMMON[@]}" \
    --cores $WIN_CORES --memory $WIN_MEM --bios ovmf \
    --efidisk0 "$STORAGE:1,efitype=4m,pre-enrolled-keys=1" --tpmstate0 "$STORAGE:1,version=v2.0" \
    --sata0 "$STORAGE:$WIN_DISK,discard=on" --net0 "e1000,bridge=$BRIDGE" \
    --ide2 "$ISO_STORE:iso/$ISO_WIN,media=cdrom" --boot "order=sata0;ide2" --vga std
fi

if [ "$APPLY" = 1 ]; then
  echo; echo "VM créées (éteintes). Suite : docs/PROXMOX.md, « Environnement de test »."
else
  echo; echo "Simulation : rien n'a été créé. Relancez avec --apply."
fi
