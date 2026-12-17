#!/bin/bash
# Partage Samba : dossier /srv/samba/<partage>, lecture et écriture pour le groupe sambashare, compte Samba du compte
# choisi. Relancé : le partage est réécrit et le mot de passe Samba remis à jour, les fichiers partagés restent.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
SHARE="${VMF_P_SHARE:-partage}"
USR="${VMF_P_USER:-labo}"
PASS="${VMF_P_PASSWORD:-P@ssw0rd}"
[[ "$SHARE" =~ ^[A-Za-z0-9_-]{1,32}$ ]] || { echo "Nom de partage invalide : lettres, chiffres, - et _ seulement"; exit 1; }
id "$USR" >/dev/null 2>&1 || { echo "Le compte « $USR » n'existe pas dans la VM"; exit 1; }
apt-get update
apt-get install -y samba smbclient
DIR="/srv/samba/$SHARE"
mkdir -p "$DIR"
groupadd -f sambashare
usermod -aG sambashare "$USR"
chown root:sambashare "$DIR"
chmod 2775 "$DIR"
conf=/etc/samba/smb.conf
# Ancienne section de ce partage retirée (relance), puis section neuve à la fin
awk -v s="[$SHARE]" 'BEGIN{skip=0} $0==s{skip=1;next} /^\[/{skip=0} !skip' "$conf" > "$conf.new"
cat >> "$conf.new" <<CONF
[$SHARE]
   comment = Partage VM Factory
   path = $DIR
   browseable = yes
   read only = no
   valid users = @sambashare
   create mask = 0664
   directory mask = 2775
   force group = sambashare
CONF
testparm -s "$conf.new" >/dev/null 2>&1 || { echo "Configuration Samba invalide"; rm -f "$conf.new"; exit 1; }
mv "$conf.new" "$conf"
printf '%s\n%s\n' "$PASS" "$PASS" | smbpasswd -a -s "$USR" >/dev/null
smbpasswd -e "$USR" >/dev/null
systemctl enable smbd
systemctl restart smbd
smbclient -L 127.0.0.1 -U "$USR%$PASS" 2>/dev/null | grep -q "$SHARE" || { echo "Le partage ne répond pas"; exit 1; }
echo "Partage $SHARE ($DIR) accessible avec le compte $USR"
