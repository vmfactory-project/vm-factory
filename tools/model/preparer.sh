#!/bin/bash
# PREPARER pour Linux : transforme le CLONE d'une VM maîtresse Linux (installée à la main : Linux Mint, AlmaLinux,
# Ubuntu…) en image VM Factory prête à publier. Équivalent de PREPARER.cmd pour Windows.
#
# Dans le clone, CD d'outils inséré (MODELTOOLS), ou depuis l'archive du dépôt téléchargée sur GitHub (tools/model) :
#   sudo bash <dossier du CD>/preparer.sh            vérifie, installe l'agent, nettoie, puis éteint la VM
#   sudo bash <dossier du CD>/preparer.sh --verifier seulement les vérifications (ne modifie rien)
#   sudo bash <dossier du CD>/preparer.sh --proxmox  image destinée à Proxmox VE (VM maîtresse créée dans Proxmox) :
#                                                    agent invité QEMU exigé (installé s'il manque), outils
#                                                    VirtualBox facultatifs
#
# Prérequis : démarrage BIOS, disque SATA, partition / en dernier
# sans LVM, NetworkManager, compte de connexion (« user » par défaut), outils invités VirtualBox et VMware.
set -u
DIR=$(cd "$(dirname "$0")" && pwd)
# Script lancé depuis une copie du dépôt (archive téléchargée sur GitHub, sans CD d'outils) : l'agent est dans
# agents/linux, deux dossiers au-dessus de tools/model
if [ ! -f "$DIR/lab-init.sh" ] && [ -f "$DIR/../../agents/linux/lab-init.sh" ]; then AGENT_DIR=$(cd "$DIR/../../agents/linux" && pwd)
else AGENT_DIR=$DIR; fi
CHECK_ONLY=0
PROXMOX=0
ACCOUNT=""
for a in "$@"; do
  case "$a" in
    --verifier) CHECK_ONLY=1 ;;
    --proxmox)  PROXMOX=1 ;;
    --compte=*) ACCOUNT=${a#--compte=} ;;
    *) echo "Option inconnue : $a (options : --verifier, --proxmox, --compte=<nom>)"; exit 2 ;;
  esac
done
[ -n "$ACCOUNT" ] || ACCOUNT=user   # VM Factory 2.0 (grand public) : « user » par défaut, en local comme sur Proxmox

ERR=0
ok()   { printf '  [OK]     %s\n' "$*"; }
warn() { printf '  [--]     %s\n' "$*"; }
bad()  { printf '  [ÉCHEC]  %s\n' "$*"; ERR=$((ERR + 1)); }

[ "$(id -u)" = 0 ] || { echo "Lancez ce script avec sudo : sudo bash $0"; exit 1; }
# shellcheck disable=SC1091
. /etc/os-release
case " ${ID:-} ${ID_LIKE:-} " in
  *" ubuntu "*)                          FAMILY=ubuntu; VBOX=Ubuntu_64;  VMW=ubuntu-64 ;;
  *" debian "*)                          FAMILY=debian; VBOX=Debian_64;  VMW=debian12-64 ;;
  *" rhel "*|*" fedora "*|*" centos "*)  FAMILY=redhat; VBOX=RedHat_64;  VMW=rhel9-64 ;;
  *)                                     FAMILY=${ID:-inconnue}; VBOX=Linux_64; VMW=other5xlinux-64 ;;
esac
# Bureau installé : la VM démarre sur un écran de connexion graphique
DESKTOP=0
if [ "$(systemctl get-default 2>/dev/null)" = graphical.target ] && [ -e /etc/systemd/system/display-manager.service ]; then DESKTOP=1; fi
have() { command -v "$1" >/dev/null 2>&1; }
install_pkg() {   # installe un paquet si le gestionnaire est là (VM avec Internet)
  if have apt-get; then DEBIAN_FRONTEND=noninteractive apt-get install -y "$@" >/dev/null 2>&1
  elif have dnf; then dnf -y install "$@" >/dev/null 2>&1
  else return 1; fi
}

echo "=== PREPARER (Linux) : ${PRETTY_NAME:-$ID}, famille « $FAMILY »$([ "$DESKTOP" = 1 ] && echo ", avec bureau")"
echo
echo "1. Vérifications"
if [ -d /sys/firmware/efi ]; then bad "la VM a démarré en EFI : décochez « Activer EFI » (VM maîtresse) et réinstallez"; else ok "démarrage BIOS"; fi

src=$(findmnt -no SOURCE / 2>/dev/null); fs=$(findmnt -no FSTYPE / 2>/dev/null)
case "$src" in
  /dev/sd[a-z][0-9]*)
    disk=${src%%[0-9]*}
    last=$(lsblk -nlo NAME,TYPE "$disk" | awk '$2=="part"{n=$1} END{print n}')
    if [ "$(lsblk -ndo PTTYPE "$disk" 2>/dev/null)" = dos ] && [ "${src#"$disk"}" -ge 5 ]; then
      bad "la partition / ($src) est une partition logique : le disque ne pourrait pas être agrandi (réinstallez avec / en partition primaire)"
    elif [ "/dev/$last" = "$src" ]; then ok "partition / ($src, $fs) en dernier sur le disque"
    else bad "la partition / ($src) n'est pas la dernière du disque ($last après elle) : le disque ne pourrait pas être agrandi"; fi ;;
  /dev/mapper/*|/dev/dm-*) bad "la partition / est sur LVM ($src) : réinstallez sans LVM (partition standard)" ;;
  *) bad "partition / inattendue ($src) : disque SATA attendu (/dev/sda…)" ;;
esac
case "$fs" in ext4|xfs|btrfs) ;; *) bad "système de fichiers $fs non géré pour l'agrandissement (ext4, xfs ou btrfs)" ;; esac

if id "$ACCOUNT" >/dev/null 2>&1; then ok "compte $ACCOUNT présent"; else bad "compte $ACCOUNT absent (compte de connexion de l'image ; autre nom : --compte=<nom>)"; fi
if have nmcli; then ok "NetworkManager présent"; else bad "NetworkManager absent : l'agent ne pourrait pas régler l'adresse IP"; fi

if ! have growpart && [ "$CHECK_ONLY" = 0 ]; then install_pkg cloud-guest-utils || install_pkg cloud-utils-growpart; fi
if have growpart; then ok "growpart (agrandissement du disque)"; else bad "growpart absent : installez cloud-guest-utils (apt) ou cloud-utils-growpart (dnf)"; fi
if [ "$fs" = xfs ] && ! have xfs_growfs; then bad "xfs_growfs absent (paquet xfsprogs)"; fi

if have VBoxService || [ -e /usr/sbin/VBoxService ] || [ -e /opt/VBoxGuestAdditions-*/sbin/VBoxService ] 2>/dev/null; then
  ok "outils invités VirtualBox"
elif [ "$PROXMOX" = 1 ]; then
  warn "outils invités VirtualBox absents (sans objet pour une image Proxmox)"
else
  bad "outils invités VirtualBox absents : sans eux, la partie 4 du lanceur (logiciels) ne marche pas sous VirtualBox"
fi
# Proxmox : l'agent invité QEMU donne l'adresse IP de la VM au lanceur et servira à la partie 4
if [ "$PROXMOX" = 1 ]; then
  have_qga() { have qemu-ga || [ -x /usr/sbin/qemu-ga ] || [ -x /usr/bin/qemu-ga ]; }
  if ! have_qga && [ "$CHECK_ONLY" = 0 ]; then install_pkg qemu-guest-agent; fi
  if have_qga; then ok "agent invité QEMU (qemu-guest-agent)"
  else bad "qemu-guest-agent absent : installez le paquet qemu-guest-agent (la VM a-t-elle Internet ?)"; fi
fi
case "$FAMILY" in debian|ubuntu|redhat) ;; *) warn "distribution non prévue (ni apt ni dnf ?) : création possible, mais mises à jour non pilotées par VM Factory" ;; esac
if have vmtoolsd; then ok "outils invités VMware (open-vm-tools)"; else warn "open-vm-tools absent : copier-coller et partie 4 indisponibles sous VMware (paquet open-vm-tools)"; fi
if systemctl is-enabled sshd >/dev/null 2>&1 || systemctl is-enabled ssh >/dev/null 2>&1; then ok "serveur SSH activé"; else warn "serveur SSH non activé (connexion SSH aux VM impossible)"; fi
if [ -f "$AGENT_DIR/lab-init.sh" ] && [ -f "$AGENT_DIR/lab-init-early.service" ] && [ -f "$AGENT_DIR/lab-init-late.service" ]; then ok "agent VM Factory trouvé ($AGENT_DIR)"
else bad "agent absent ($AGENT_DIR) : refaites le CD d'outils (./tools/make-model-iso.sh) ou retéléchargez l'archive du dépôt"; fi

if [ "$ERR" -gt 0 ]; then
  echo; echo "RÉSULTAT : $ERR problème(s) à corriger. Rien n'a été modifié."; exit 1
fi
if [ "$CHECK_ONLY" = 1 ]; then
  echo; echo "RÉSULTAT : tout est prêt (rien n'a été modifié : relancez sans --verifier pour préparer l'image)."; exit 0
fi

echo
echo "2. Installation de l'agent VM Factory"
install -m 0755 "$AGENT_DIR/lab-init.sh" /usr/local/sbin/lab-init
install -m 0644 "$AGENT_DIR/lab-init-early.service" "$AGENT_DIR/lab-init-late.service" /etc/systemd/system/
have restorecon && restorecon -F /usr/local/sbin/lab-init /etc/systemd/system/lab-init-early.service /etc/systemd/system/lab-init-late.service
systemctl daemon-reload
systemctl enable lab-init-early.service lab-init-late.service >/dev/null 2>&1 && ok "agent installé et activé" || { bad "activation de l'agent impossible"; exit 1; }
# Proxmox : service de l'agent invité QEMU (sous Debian, il démarre seul quand Proxmox branche son port virtio ;
# « enable » peut répondre « static » : ce n'est pas une erreur)
if [ "$PROXMOX" = 1 ]; then systemctl enable qemu-guest-agent >/dev/null 2>&1 || true; fi
# AlmaLinux, Rocky… : l'agent invité refuse d'origine les commandes et les fichiers venant de Proxmox (réglage des
# réseaux, mises à jour et suivi impossibles). On n'interdit plus que la mise en veille.
QGA="${PREPARER_QGA:-/etc/sysconfig/qemu-ga}"
if [ "$PROXMOX" = 1 ] && [ -f "$QGA" ]; then
  no=guest-suspend-disk,guest-suspend-ram,guest-suspend-hybrid
  sed -i -E "s/^(BLACKLIST_RPC|BLOCK_RPCS)=.*/\1=$no/; s/^FILTER_RPC_ARGS=.*/FILTER_RPC_ARGS=\"--block-rpcs=$no\"/; s/^ALLOW_RPCS=/#ALLOW_RPCS=/" "$QGA"
  if grep -qE '^[A-Z_]+=.*guest-exec' "$QGA"; then bad "agent invité : commandes encore bloquées dans $QGA"
  else ok "agent invité : commandes de VM Factory autorisées ($QGA)"; fi
fi
# SELinux (mêmes distributions) : le domaine de l'agent invité n'a pas le droit de lancer dnf ou nmcli. Seul CE domaine
# passe en mode permissif ; SELinux reste actif pour tout le reste de la VM.
if [ "$PROXMOX" = 1 ] && have semodule && [ -e /sys/fs/selinux/enforce ]; then
  echo '(typepermissive virt_qemu_ga_t)' > /tmp/vmf-qemu-ga.cil
  if semodule -X 300 -i /tmp/vmf-qemu-ga.cil; then ok "SELinux : agent invité QEMU autorisé (module vmf-qemu-ga)"
  else bad "SELinux : module vmf-qemu-ga non chargé (mises à jour et réglage du réseau impossibles)"; fi
  rm -f /tmp/vmf-qemu-ga.cil
fi
# Bureau : après un moment d'inactivité, il met la machine en veille ; une VM en veille ne répond plus
if [ "$DESKTOP" = 1 ]; then
  systemctl mask sleep.target suspend.target hibernate.target hybrid-sleep.target >/dev/null 2>&1 && ok "bureau : mise en veille désactivée"
fi
if [ "$PROXMOX" = 1 ] && [ "$ERR" -gt 0 ]; then echo; echo "RÉSULTAT : $ERR problème(s). Corrigez, puis relancez ce script (la VM n'a pas été éteinte)."; exit 1; fi
# SELinux (AlmaLinux…) : les outils invités VirtualBox, installés dans /opt, n'ont pas les bonnes étiquettes, et leur
# service (unconfined_service_t) n'a pas le droit de lancer une commande sous le compte de la VM (unconfined_t) ; la
# vérification du mot de passe (unix_chkpwd) est alors lancée dans ce même contexte, refusé aussi. Sans ces deux règles,
# la partie 4 du lanceur échouait (VERR_ACCESS_DENIED, puis « user was not able to logon »). Règles en CIL : semodule
# les charge sans outil de compilation.
if have semodule && [ -e /sys/fs/selinux/enforce ]; then
  for d in /opt/VBoxGuestAdditions-*; do [ -d "$d" ] && restorecon -RF "$d"; done
  printf '%s\n' '(allow unconfined_service_t unconfined_t (process (transition)))' \
    '(allow unconfined_t chkpwd_exec_t (file (entrypoint)))' > /tmp/vmf-vboxservice.cil
  if semodule -X 300 -i /tmp/vmf-vboxservice.cil; then ok "SELinux : outils invités VirtualBox autorisés (module vmf-vboxservice)"
  else bad "SELinux : module vmf-vboxservice non chargé (partie 4 du lanceur impossible sous VirtualBox)"; fi
  rm -f /tmp/vmf-vboxservice.cil
  systemctl restart vboxadd-service >/dev/null 2>&1 || true
fi
# Dépôts AlmaLinux : la liste des miroirs donne surtout des miroirs en http, que certains réseaux interceptent (dnf :
# « repomd.xml parser error ») ; on passe par le dépôt principal en https (ligne baseurl fournie en commentaire).
for f in /etc/yum.repos.d/almalinux*.repo; do
  [ -f "$f" ] && grep -q '^mirrorlist=' "$f" && grep -q '^# *baseurl=https://repo.almalinux.org/' "$f" || continue
  sed -i 's|^mirrorlist=|#mirrorlist=|; s|^# *baseurl=https://repo.almalinux.org/|baseurl=https://repo.almalinux.org/|' "$f"
  ok "dépôt principal en https : $(basename "$f")"
done
# mcelog (erreurs matérielles du processeur) échoue toujours dans une VM : processeur virtuel sans cette fonction
if systemctl is-enabled mcelog.service >/dev/null 2>&1; then
  systemctl disable mcelog.service >/dev/null 2>&1 && ok "mcelog désactivé (sans objet dans une VM)"
fi
printf 'family=%s\nprepared=%s\nproxmox=%s\n' "$FAMILY" "$(date '+%F %T')" "$PROXMOX" > /etc/vmfactory-image

echo
echo "3. Nettoyage (identité de la machine, journaux, historique)"
# Debian : NetworkManager ne s'occupe pas d'une carte déclarée dans ce fichier (écrit par l'installateur)
if have ifup && [ -f /etc/network/interfaces ] && [ ! -e /sys/class/net/eth0 ]; then
  printf 'auto lo\niface lo inet loopback\n' > /etc/network/interfaces
fi
rm -f /etc/NetworkManager/system-connections/*            # profils réseau de l'installation (l'agent écrit le sien)
rm -f /var/lib/NetworkManager/*.lease /var/lib/NetworkManager/internal-* /var/lib/dhcp/*.leases 2>/dev/null
rm -f /etc/ssh/ssh_host_*                                 # clés SSH : recréées par l'agent dans chaque VM
truncate -s 0 /etc/machine-id                             # identifiant de machine : recréé au premier démarrage
[ -L /var/lib/dbus/machine-id ] || rm -f /var/lib/dbus/machine-id
rm -f /var/lib/systemd/random-seed
rm -rf /var/lib/lab-init /var/log/lab-init.log
if have apt-get; then apt-get clean >/dev/null 2>&1; fi
if have dnf; then dnf clean all >/dev/null 2>&1; fi
rm -rf /tmp/* /var/tmp/* 2>/dev/null
journalctl --rotate >/dev/null 2>&1; journalctl --vacuum-time=1s >/dev/null 2>&1
find /var/log -type f \( -name '*.log' -o -name 'messages' -o -name 'syslog' -o -name 'secure' \) -exec truncate -s 0 {} + 2>/dev/null
rm -f /root/.bash_history /home/*/.bash_history
ok "nettoyage terminé"

echo
echo "4. Remplissage de l'espace libre par des zéros (image compressée plus petite : quelques minutes)"
dd if=/dev/zero of=/zero.fill bs=4M status=none 2>/dev/null; sync; rm -f /zero.fill; sync
ok "espace libre remis à zéro"

size=$(lsblk -bndo SIZE "${disk:-/dev/sda}" 2>/dev/null); size=$(( ${size:-0} / 1024 / 1024 / 1024 ))
echo
echo "=== Image prête. Valeurs à reporter dans templates/<id>/template.toml :"
echo "    family = \"$FAMILY\""
echo "    user = \"$ACCOUNT\""
echo "    [hw] disk_gb = $size ; vbox_ostype = \"$VBOX\" ; vmware_guestos = \"$VMW\""
echo
echo "Arrêt de la VM dans 30 secondes (Ctrl+C pour annuler). NE PLUS LA DÉMARRER : elle se configurerait comme une VM créée par VM Factory."
sleep 30
poweroff
