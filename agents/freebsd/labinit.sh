#!/bin/sh
# labinit.sh : agent de pfSense (version 2).
# Installé dans /usr/local/etc/rc.d/ (pfSense exécute ces scripts *.sh à chaque démarrage).
#
# 1. Première configuration. Le lanceur attache un CD "LABCFG" contenant config.xml (généré pour le laboratoire)
#    et lab.env. Si c'est une nouvelle instance : on installe ce config.xml, on y met le hash du mot de passe,
#    puis on redémarre UNE fois pour que pfSense applique tout (interfaces, adresses, règles).
# 2. Modifications ponctuelles (relais DHCP, et plus tard d'autres réglages). Le lanceur insère un CD contenant
#    patch.env (VMF_PATCH_ID) et patch.php, un script PHP qui modifie seulement la partie voulue de la configuration
#    par les fonctions de pfSense. Il est exécuté une seule fois par identifiant, au démarrage ou, VM allumée,
#    dans les 20 secondes (surveillance du lecteur). Le reste de la configuration, y compris les réglages faits
#    à la main, n'est pas touché. Le résultat est écrit sur le port série COM1, que le lanceur lit :
#       VMF|AGENT|2                     au démarrage de la surveillance
#       VMF|PATCH|<id>|OK|<message>     ou   VMF|PATCH|<id>|FAIL|<message>
# Un CD de modification ne contient PAS lab.env : un ancien agent (version 1) l'ignore donc sans rien toucher.

case "$1" in start|"") MODE=boot ;; watch) MODE=watch ;; *) exit 0 ;; esac

STATE=/var/db/labinit
LOG=/var/log/labinit.log
CONF=/cf/conf/config.xml
MNT=/mnt/labcfg
mkdir -p "$STATE" "$MNT"
log() { echo "$(date '+%F %T') $*" >> "$LOG"; }
serial() { printf '%s\r\n' "$*" > /dev/cuau0 2>/dev/null; }

# mount_cd : monte le premier lecteur qui contient un CD lisible ; 0 si monté
mount_cd() {
    umount "$MNT" 2>/dev/null
    for d in /dev/cd0 /dev/cd1 /dev/cd2 /dev/acd0; do
        [ -e "$d" ] || continue
        mount_cd9660 "$d" "$MNT" 2>/dev/null || continue
        if [ -f "$MNT/lab.env" ] || [ -f "$MNT/patch.env" ]; then return 0; fi
        umount "$MNT" 2>/dev/null
    done
    return 1
}

# apply_patch : exécute patch.php une fois par identifiant
apply_patch() {
    [ -f "$MNT/patch.env" ] && [ -f "$MNT/patch.php" ] || return 0
    VMF_PATCH_ID=""
    . "$MNT/patch.env"
    [ -n "$VMF_PATCH_ID" ] || return 0
    [ "$VMF_PATCH_ID" = "$(cat "$STATE/patch-id" 2>/dev/null)" ] && return 0
    log "Modification $VMF_PATCH_ID : ${VMF_PATCH_DESC:-?}"
    cp "$CONF" "$CONF.pre-patch" 2>/dev/null
    out=$(/usr/local/bin/php -f "$MNT/patch.php" 2>&1); rc=$?
    out=$(echo "$out" | tr '\r\n|' '  /' | cut -c1-300)
    echo "$VMF_PATCH_ID" > "$STATE/patch-id" # même en cas d'échec : pas de nouvel essai en boucle
    if [ "$rc" -eq 0 ]; then
        log "  OK : $out"; serial "VMF|PATCH|$VMF_PATCH_ID|OK|$out"
    else
        log "  ECHEC ($rc) : $out"; serial "VMF|PATCH|$VMF_PATCH_ID|FAIL|$out"
    fi
}

if [ "$MODE" = watch ]; then
    serial "VMF|AGENT|2"
    while :; do
        if mount_cd; then
            apply_patch
            umount "$MNT" 2>/dev/null
        fi
        sleep 20
    done
fi

# ---- démarrage
tries=90
[ -f "$STATE/instance-id" ] && tries=5
i=0
while [ "$i" -lt "$tries" ]; do
    mount_cd && break
    i=$((i + 1)); sleep 1
done
if mount | grep -q " on $MNT "; then
    if [ -f "$MNT/lab.env" ]; then
        . "$MNT/lab.env"
        old=$(cat "$STATE/instance-id" 2>/dev/null)
        if [ -n "$LAB_INSTANCE_ID" ] && [ "$LAB_INSTANCE_ID" != "$old" ] && [ -f "$MNT/config.xml" ]; then
            log "Nouvelle instance $LAB_INSTANCE_ID : installation de config.xml"
            hash=$(/usr/local/bin/php -r 'echo password_hash($argv[1], PASSWORD_BCRYPT);' -- "${LAB_ADMIN_PASSWORD:-pfsense}")
            if [ -z "$hash" ]; then log "ECHEC : impossible de calculer le hash du mot de passe"; umount "$MNT"; exit 1; fi
            cp "$CONF" "$CONF.pre-labinit" 2>/dev/null
            /usr/local/bin/php -r '
              $c = file_get_contents($argv[1]);
              if ($c === false || strpos($c, "<pfsense>") === false) exit(1);
              if (file_put_contents($argv[3], str_replace("@@ADMIN_BCRYPT@@", $argv[2], $c)) === false) exit(1);
            ' -- "$MNT/config.xml" "$hash" "$CONF"
            if [ $? -ne 0 ]; then log "ECHEC : écriture de $CONF"; cp "$CONF.pre-labinit" "$CONF"; umount "$MNT"; exit 1; fi
            echo "$LAB_INSTANCE_ID" > "$STATE/instance-id"
            rm -f /tmp/config.cache
            umount "$MNT" 2>/dev/null
            sync
            log "Redémarrage pour appliquer la configuration"
            /sbin/reboot
            exit 0
        fi
    fi
    apply_patch
    umount "$MNT" 2>/dev/null
else
    log "Aucun CD LABCFG"
fi

# surveillance du lecteur (modifications envoyées VM allumée)
if [ ! -f /var/run/labinit-watch.pid ] || ! kill -0 "$(cat /var/run/labinit-watch.pid)" 2>/dev/null; then
    /usr/sbin/daemon -f -p /var/run/labinit-watch.pid /bin/sh /usr/local/etc/rc.d/labinit.sh watch
fi
exit 0
