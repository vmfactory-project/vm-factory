#!/bin/sh
# PREPARER pour pfSense (Proxmox VE, sans Shell sur le noeud ni envoi d'ISO).
# A lancer UNE fois dans la console de la VM pfSense maitresse fraichement installee (option 8 "Shell"),
# avec un WAN qui donne acces a Internet :
#   fetch -o /tmp/p.sh https://raw.githubusercontent.com/vmfactory-project/vm-factory/v2/tools/model/preparer-pfsense.sh
#   sh /tmp/p.sh
# Installe l'agent invite QEMU (paquet qemu-guest-agent) et l'agent VM Factory (labinit.sh), nettoie, puis eteint
# la VM. Ensuite, dans Proxmox : retirer le CD d'installation et convertir la VM en modele.
# Messages en ASCII : la console de pfSense n'affiche pas toujours les accents.
# Option : --verifier (seulement les verifications, ne modifie rien).
set -u
BASE=${VMF_BASE:-https://raw.githubusercontent.com/vmfactory-project/vm-factory/v2}
CHECK_ONLY=0
for a in "$@"; do
    case "$a" in
        --verifier) CHECK_ONLY=1 ;;
        *) echo "Option inconnue : $a (option : --verifier)"; exit 2 ;;
    esac
done
FAIL=0
ok()  { echo "  [OK]  $*"; }
bad() { echo "  [!!]  $*"; FAIL=1; }

echo "== Verifications"
if [ -f /etc/version ] && [ -d /cf/conf ]; then ok "pfSense $(cat /etc/version)"; else bad "ce n'est pas un pfSense installe"; fi
[ "$(id -u)" = 0 ] && ok "compte root" || bad "lancez ce script en root (option 8 du menu de la console)"
if host -W 5 raw.githubusercontent.com >/dev/null 2>&1 || ping -c 1 -t 5 raw.githubusercontent.com >/dev/null 2>&1; then
    ok "acces a Internet (WAN)"
else
    bad "pas d'acces a Internet : le WAN (em0) doit etre sur un pont qui donne Internet"
fi
if ls /dev/vtcon/org.qemu.guest_agent.0 >/dev/null 2>&1; then ok "canal de l'agent invite present (option "Agent QEMU" de la VM)"
else bad "canal de l'agent invite absent : dans Proxmox, VM > Options > Agent QEMU > cocher "Utiliser l agent invite QEMU", puis redemarrer la VM"; fi
nics=$(ifconfig -l | tr ' ' '\n' | grep -c '^em')
[ "$nics" -ge 1 ] && ok "$nics carte(s) Intel E1000 (em)" || bad "aucune carte em0 : choisissez le modele Intel E1000 pour la carte reseau"
if [ "$FAIL" -ne 0 ]; then echo "== Corrigez les points [!!] puis relancez."; exit 1; fi
[ "$CHECK_ONLY" -eq 1 ] && { echo "== Tout est bon (verification seulement, rien n'a ete modifie)."; exit 0; }

echo "== Agent invite QEMU"
if ! pkg info -e qemu-guest-agent; then
    env ASSUME_ALWAYS_YES=yes pkg install -y qemu-guest-agent || { echo "ECHEC : pkg install qemu-guest-agent"; exit 1; }
fi
# pfSense ignore rc.conf pour les paquets : rc.conf.local + petit script lance au demarrage (*.sh de rc.d)
for line in 'qemu_guest_agent_enable="YES"' 'qemu_guest_agent_flags="-d -v -l /var/log/qemu-ga.log"'; do
    grep -qxF "$line" /etc/rc.conf.local 2>/dev/null || echo "$line" >> /etc/rc.conf.local
done
cat > /usr/local/etc/rc.d/qemu-agent.sh <<'EOF'
#!/bin/sh
sleep 3
service qemu-guest-agent start
EOF
chmod 755 /usr/local/etc/rc.d/qemu-agent.sh
service qemu-guest-agent restart >/dev/null 2>&1 || service qemu-guest-agent start >/dev/null 2>&1
ok "qemu-guest-agent installe et lance au demarrage"

echo "== Agent VM Factory (labinit)"
fetch -q -o /usr/local/etc/rc.d/labinit.sh "$BASE/agents/freebsd/labinit.sh" || { echo "ECHEC : telechargement de labinit.sh"; exit 1; }
chmod 755 /usr/local/etc/rc.d/labinit.sh
grep -q "incoming" /usr/local/etc/rc.d/labinit.sh && ok "labinit.sh installe" || { echo "ECHEC : labinit.sh trop ancien"; exit 1; }

echo "== Nettoyage"
rm -rf /var/db/labinit /var/log/labinit.log
rm -f /var/db/dhclient.leases.* /cf/conf/trigger_initial_wizard
rm -rf /tmp/* 2>/dev/null
ok "etat de l'agent, baux DHCP et fichiers temporaires effaces"

echo "== Termine : la VM s'eteint dans 10 secondes. Ne la redemarrez plus."
echo "   Dans Proxmox : Materiel > Lecteur CD/DVD > Aucun media, puis clic droit > Convertir en modele."
sleep 10
/sbin/poweroff
