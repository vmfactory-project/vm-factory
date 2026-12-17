#!/bin/sh
# Exécuté DANS l'installateur pfSense (shell proposé en fin d'installation) par la commande de boot de Packer.
# Dépose la configuration de base et l'agent labinit dans le système fraîchement installé.
BASE="$1"
D=""; [ -d /mnt/cf ] && D=/mnt          # le shell est parfois chrooté dans le système cible, parfois non
mkdir -p "$D/cf/conf" "$D/usr/local/etc/rc.d"
fetch -o "$D/cf/conf/config.xml" "$BASE/config-base.xml" || exit 1
fetch -o "$D/usr/local/etc/rc.d/labinit.sh" "$BASE/labinit.sh" || exit 1
chmod 755 "$D/usr/local/etc/rc.d/labinit.sh"
rm -f "$D/cf/conf/trigger_initial_wizard"   # pas d'assistant de configuration : la configuration vient du lanceur
echo "post-install pfSense : OK"
