#!/bin/bash
# Fabrique work/model-tools.iso : le CD d'outils a brancher dans une VM "modele" faite a la main.
# Windows : ouvrir le CD, double-cliquer PREPARER.cmd. Linux : sudo bash <CD>/preparer.sh.
# Linux : la VM doit respecter les prérequis indiqués en tête de tools/model/preparer.sh.
set -euo pipefail
cd "$(dirname "$0")/.."
W=work/model-tools
rm -rf "$W"; mkdir -p "$W"
cp tools/model/PREPARER.cmd tools/model/prepare-model.ps1 "$W/"
cp agents/windows/lab-init.ps1 agents/windows/install-agent.ps1 "$W/"
cp builders/windows/cleanup.ps1 builders/windows/sysprep-unattend.xml.tpl "$W/"
# Linux installé à la main (Linux Mint, AlmaLinux…) : preparer.sh et l'agent Linux
cp tools/model/preparer.sh agents/linux/lab-init.sh agents/linux/lab-init-early.service agents/linux/lab-init-late.service "$W/"
if command -v genisoimage >/dev/null 2>&1; then MK=genisoimage; else MK=xorrisofs; fi
$MK -V MODELTOOLS -J -r -o work/model-tools.iso "$W" >/dev/null 2>&1
echo "OK : work/model-tools.iso ($(du -h work/model-tools.iso | cut -f1))"
