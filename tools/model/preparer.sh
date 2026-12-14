#!/bin/bash
# PREPARER pour Linux : transforme le CLONE d'une VM maîtresse Linux (installée à la main : Linux Mint, AlmaLinux,
# Ubuntu…) en image VM Factory prête à publier. Équivalent de PREPARER.cmd pour Windows.
#
# Dans le clone, CD d'outils inséré (MODELTOOLS) :
#   sudo bash <dossier du CD>/preparer.sh            vérifie, installe l'agent, nettoie, puis éteint la VM
#   sudo bash <dossier du CD>/preparer.sh --verifier seulement les vérifications (ne modifie rien)
#
# Prérequis (procédure enseignant, « Ajouter un autre Linux ») : démarrage BIOS, disque SATA, partition / en dernier
# sans LVM, NetworkManager, compte de connexion (labo par défaut), outils invités VirtualBox et VMware.
set -u
DIR=$(cd "$(dirname "$0")" && pwd)
CHECK_ONLY=0
ACCOUNT=labo
for a in "$@"; do
  case "$a" in
    --verifier) CHECK_ONLY=1 ;;
    --compte=*) ACCOUNT=${a#--compte=} ;;
    *) echo "Option inconnue : $a (options : --verifier, --compte=<nom>)"; exit 2 ;;
  esac
done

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
have() { command -v "$1" >/dev/null 2>&1; }
install_pkg() {   # installe un paquet si le gestionnaire est là (VM avec Internet)
  if have apt-get; then DEBIAN_FRONTEND=noninteractive apt-get install -y "$@" >/dev/null 2>&1
  elif have dnf; then dnf -y install "$@" >/dev/null 2>&1
  else return 1; fi
}

echo "=== PREPARER (Linux) : ${PRETTY_NAME:-$ID}, famille « $FAMILY »"
echo
echo "1. Vérifications"
if [ -d /sys/firmware/efi ]; then bad "la VM a démarré en EFI : décochez « Activer EFI » (VM maîtresse) et réinstallez"; else ok "démarrage BIOS"; fi

src=$(findmnt -no SOURCE / 2>/dev/null); fs=$(findmnt -no FSTYPE / 2>/dev/null)
case "$src" in
  /dev/sd[a-z][0-9]*)
    disk=${src%%[0-9]*}
    last=$(lsblk -nlo NAME,TYPE "$disk" | awk '$2=="part"{n=$1} END{print n}')
    if [ "/dev/$last" = "$src" ]; then ok "partition / ($src, $fs) en dernier sur le disque"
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
else
  bad "outils invités VirtualBox absents : sans eux, la partie 4 du lanceur (logiciels) ne marche pas sous VirtualBox"
fi
if have vmtoolsd; then ok "outils invités VMware (open-vm-tools)"; else warn "open-vm-tools absent : copier-coller et partie 4 indisponibles sous VMware (paquet open-vm-tools)"; fi
if systemctl is-enabled sshd >/dev/null 2>&1 || systemctl is-enabled ssh >/dev/null 2>&1; then ok "serveur SSH activé"; else warn "serveur SSH non activé (connexion SSH aux VM impossible)"; fi
if [ -f "$DIR/lab-init.sh" ] && [ -f "$DIR/lab-init-early.service" ] && [ -f "$DIR/lab-init-late.service" ]; then ok "agent présent sur le CD"
else bad "agent absent du CD ($DIR) : refaites le CD d'outils (./tools/make-model-iso.sh)"; fi

if [ "$ERR" -gt 0 ]; then
  echo; echo "RÉSULTAT : $ERR problème(s) à corriger. Rien n'a été modifié."; exit 1
fi
if [ "$CHECK_ONLY" = 1 ]; then
  echo; echo "RÉSULTAT : tout est prêt (rien n'a été modifié : relancez sans --verifier pour préparer l'image)."; exit 0
fi

echo
echo "2. Installation de l'agent VM Factory"
install -m 0755 "$DIR/lab-init.sh" /usr/local/sbin/lab-init
install -m 0644 "$DIR/lab-init-early.service" "$DIR/lab-init-late.service" /etc/systemd/system/
have restorecon && restorecon -F /usr/local/sbin/lab-init /etc/systemd/system/lab-init-early.service /etc/systemd/system/lab-init-late.service
systemctl daemon-reload
systemctl enable lab-init-early.service lab-init-late.service >/dev/null 2>&1 && ok "agent installé et activé" || { bad "activation de l'agent impossible"; exit 1; }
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
# Dépôts AlmaLinux : la liste des miroirs donne surtout des miroirs en http, que le réseau de l'établissement intercepte (dnf :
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
printf 'family=%s\nprepared=%s\n' "$FAMILY" "$(date '+%F %T')" > /etc/vmfactory-image

echo
echo "3. Nettoyage (identité de la machine, journaux, historique)"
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
echo "Arrêt de la VM dans 30 secondes (Ctrl+C pour annuler). NE PLUS LA DÉMARRER : elle se configurerait comme une VM d'élève."
sleep 30
poweroff
