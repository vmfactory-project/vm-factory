#!/bin/bash
# Exécuté DANS la VM Debian (root) : outils invités des deux hyperviseurs, agent lab-init, réglages.
set -eux
export DEBIAN_FRONTEND=noninteractive
apt-get update

# Outils invités : les deux, pour que l'image marche sur VMware ET VirtualBox.
# Chaque service ne démarre que sur son hyperviseur (ConditionVirtualization dans les unités).
# Échec toléré : un paquet indisponible ne doit pas empêcher de fabriquer le template.
apt-get install -y open-vm-tools || echo "AVERTISSEMENT : open-vm-tools indisponible"
apt-get install -y virtualbox-guest-utils || echo "AVERTISSEMENT : virtualbox-guest-utils indisponible"

# Debian 13 ne fournit plus les paquets virtualbox-guest-* : sur la version graphique, on installe les Guest Additions
# officielles d'Oracle (écran ajusté à la fenêtre, presse-papiers partagé). Les modules sont compilés pour le noyau
# de l'image ; compilateur et en-têtes restent installés pour qu'une mise à jour du noyau les recompile.
install_vbox_ga() {
  apt-get install -y build-essential dkms bzip2 curl linux-headers-amd64 "linux-headers-$(uname -r)" || return 1
  local v
  v=$(curl -fsSL https://download.virtualbox.org/virtualbox/LATEST-STABLE.TXT)
  [ -n "$v" ] || return 1
  curl -fsSL -o /tmp/vboxga.iso "https://download.virtualbox.org/virtualbox/$v/VBoxGuestAdditions_$v.iso" || return 1
  mkdir -p /mnt/vboxga
  mount -o loop,ro /tmp/vboxga.iso /mnt/vboxga || return 1
  # Code 2 attendu ici : la fabrication tourne sous QEMU, les modules ne peuvent pas être chargés tout de suite
  sh /mnt/vboxga/VBoxLinuxAdditions.run || true
  umount /mnt/vboxga; rm -f /tmp/vboxga.iso
  /sbin/rcvboxadd quicksetup all || true          # modules pour tous les noyaux installés
  # Services actifs seulement sous VirtualBox (pas de [FAILED] au démarrage sous VMware)
  for u in vboxadd vboxadd-service; do
    mkdir -p "/etc/systemd/system/$u.service.d"
    printf '[Unit]\nConditionVirtualization=oracle\n' > "/etc/systemd/system/$u.service.d/10-lab-vbox-only.conf"
  done
  ls /lib/modules/*/misc/vboxguest.ko* >/dev/null 2>&1 && echo "Guest Additions VirtualBox $v installées"
}

if dpkg -s lightdm >/dev/null 2>&1; then
  apt-get install -y open-vm-tools-desktop || true
  if ! apt-get install -y virtualbox-guest-x11; then
    install_vbox_ga || echo "AVERTISSEMENT : Guest Additions VirtualBox non installées"
  fi
  mkdir -p /etc/lightdm/lightdm.conf.d
  # Pas d'ouverture de session automatique (15/12) : l'écran de connexion liste le compte, mot de passe demandé
  printf '[Seat:*]\ngreeter-hide-users=false\n' > /etc/lightdm/lightdm.conf.d/50-lab-greeter.conf
  # Compte présélectionné à l'écran de connexion (au lieu de « Autre… ») : dernier utilisateur mémorisé = compte du
  # modèle ; au 1er démarrage d'une VM, l'agent le remplace par le compte renommé (fin de lab.env, lightdmEarly).
  mkdir -p /var/lib/lightdm/.cache/lightdm-gtk-greeter
  printf '[greeter]\nlast-user=%s\n' "${SUDO_USER:-student}" > /var/lib/lightdm/.cache/lightdm-gtk-greeter/state
  chown -R lightdm:lightdm /var/lib/lightdm/.cache
  # L'écran de connexion attend le service qui tient la liste des comptes : sans cela il s'affichait avant elle et
  # ne pouvait pas présélectionner le compte (constaté le 15/12 : 10 s d'écart au 1er démarrage)
  mkdir -p /etc/systemd/system/lightdm.service.d
  printf '[Unit]\nWants=accounts-daemon.service\nAfter=accounts-daemon.service\n' > /etc/systemd/system/lightdm.service.d/10-lab-accounts.conf
else
  # Version en ligne de commande : Guest Additions aussi (sans partie graphique, ignorée faute de serveur X), pour que
  # le lanceur puisse y installer des logiciels (partie « Ajouter des logiciels », VBoxManage guestcontrol).
  if ! apt-get install -y virtualbox-guest-utils; then
    install_vbox_ga || echo "AVERTISSEMENT : Guest Additions VirtualBox non installées"
  fi
fi

# Clavier AZERTY : on l'écrit explicitement (l'installeur peut garder le clavier US malgré le preseed).
# Valable pour la console, et pour l'interface graphique (X11) sur la version GUI.
apt-get install -y keyboard-configuration console-setup
cat > /etc/default/keyboard <<'EOF'
XKBMODEL="pc105"
XKBLAYOUT="fr"
XKBVARIANT=""
XKBOPTIONS=""
BACKSPACE="guess"
EOF
setupcon --save --force || true   # enregistre le clavier de la console (pris en compte par l'initramfs ci-dessous)

# Version graphique : NetworkManager (installé avec XFCE) prendrait eth0 et ignorerait l'IP écrite par lab-init
# dans /etc/network/interfaces. On le tient à l'écart de eth0 : une seule méthode (ifupdown) sur toutes les images.
if dpkg -s network-manager >/dev/null 2>&1; then
  mkdir -p /etc/NetworkManager/conf.d
  printf '[keyfile]\nunmanaged-devices=interface-name:eth0\n' > /etc/NetworkManager/conf.d/10-lab-unmanaged.conf
fi

# L'image est construite en SATA/e1000 ; on garde tout de même tous les pilotes de stockage dans l'initramfs
# (au cas où le disque serait attaché autrement : NVMe, SCSI LSI…).
sed -i 's/^MODULES=.*/MODULES=most/' /etc/initramfs-tools/initramfs.conf
update-initramfs -u -k all

# Agrandissement du disque : growpart (paquet cloud-guest-utils) étend /dev/sda1 quand le disque a grandi.
apt-get install -y cloud-guest-utils

# Échange dans un fichier (l'image n'a pas de partition d'échange : elle bloquerait l'agrandissement)
if ! grep -q '^/swapfile' /etc/fstab; then
  fallocate -l 1G /swapfile && chmod 600 /swapfile && mkswap /swapfile
  echo '/swapfile none swap sw 0 0' >> /etc/fstab
fi

# Agent de première configuration
install -m 0755 /tmp/labagent/lab-init.sh /usr/local/sbin/lab-init
install -m 0644 /tmp/labagent/lab-init-early.service /etc/systemd/system/
install -m 0644 /tmp/labagent/lab-init-late.service  /etc/systemd/system/
systemctl enable lab-init-early.service lab-init-late.service
# Debian GUI : bouton d'arrêt = extinction directe (pas la fenêtre « Déconnexion » de Xfce quand le lanceur arrête la VM)
if [ -d /etc/xdg/xfce4 ]; then
  mkdir -p /etc/xdg/xfce4/xfconf/xfce-perchannel-xml
  cat > /etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfce4-power-manager.xml <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<channel name="xfce4-power-manager" version="1.0">
  <property name="xfce4-power-manager" type="empty">
    <property name="power-button-action" type="uint" value="4"/>
    <property name="logind-handle-power-key" type="bool" value="true"/>
  </property>
</channel>
XML
fi
# Debian 13 : générateur SSH de systemd (AF_VSOCK, absent sous VirtualBox/VMware) : messages inutiles sur la console
if [ -x /usr/lib/systemd/system-generators/systemd-ssh-generator ]; then
  mkdir -p /etc/systemd/system-generators
  ln -sf /dev/null /etc/systemd/system-generators/systemd-ssh-generator
fi

# GRUB court
sed -i 's/^GRUB_TIMEOUT=.*/GRUB_TIMEOUT=2/' /etc/default/grub
update-grub
