#!/bin/bash
# Serveur DHCP (isc-dhcp-server). Variables LAB_* fournies par l'agent lab-init.
# Réseau servi : celui de la plage demandée, qui peut être un AUTRE réseau que celui de la VM (ex. lan_client derrière
# le relais DHCP de pfSense) ; routeur distribué = passerelle pfSense de ce réseau. Sans plage : réseau de la VM, .100 à .200.
set -euo pipefail
ip2int() { local IFS=.; local a b c d; read -r a b c d <<<"$1"; echo $(( (a<<24)+(b<<16)+(c<<8)+d )); }
int2ip() { echo "$(( ($1>>24)&255 )).$(( ($1>>16)&255 )).$(( ($1>>8)&255 )).$(( $1&255 ))"; }
mask_of() { echo $(( (0xFFFFFFFF << (32-$1)) & 0xFFFFFFFF )); }

mymask=$(mask_of "$LAB_PREFIX")
mynet=$(( $(ip2int "$LAB_IP") & mymask ))
# réseau servi : par défaut celui de la VM
tnet=$mynet; tmask=$mymask; tgw="$LAB_GATEWAY"; tname="réseau de la VM"
probe="${LAB_F_DHCP_SERVER_RANGE_START:-${LAB_F_DHCP_SERVER_RANGE_END:-}}"
if [ -n "$probe" ]; then
  found=""
  for s in ${LAB_SUBNETS:-}; do                       # « nom=cidr=passerelle »
    name=${s%%=*}; rest=${s#*=}; cidr=${rest%%=*}; gw=${rest#*=}
    m=$(mask_of "${cidr#*/}")
    if [ $(( $(ip2int "$probe") & m )) -eq $(( $(ip2int "${cidr%/*}") & m )) ]; then
      tnet=$(( $(ip2int "${cidr%/*}") & m )); tmask=$m; tgw="$gw"; tname="$name"; found=1
    fi
  done
  if [ -z "$found" ] && [ $(( $(ip2int "$probe") & mymask )) -ne "$mynet" ]; then
    if [ -n "${LAB_SUBNETS:-}" ]; then
      echo "Serveur DHCP : la plage $probe n'appartient à aucun des réseaux reçus ($LAB_SUBNETS)" >&2; exit 1
    fi
    # plan d'adressage absent (VM créée par un lanceur plus ancien) : réseau déduit de la plage, passerelle = 1re adresse
    tnet=$(( $(ip2int "$probe") & mymask )); tmask=$mymask; tgw=$(int2ip $((tnet+1))); tname="déduit de la plage"
    echo "AVERTISSEMENT : plan d'adressage absent : réseau servi déduit de la plage ($(int2ip $tnet), passerelle $tgw)"
  fi
fi
start="${LAB_F_DHCP_SERVER_RANGE_START:-}"; [ -n "$start" ] || start=$(int2ip $((tnet+100)))
end="${LAB_F_DHCP_SERVER_RANGE_END:-}";     [ -n "$end" ]   || end=$(int2ip $((tnet+200)))
for a in "$start" "$end"; do
  [ $(( $(ip2int "$a") & tmask )) -eq "$tnet" ] || { echo "Serveur DHCP : $a n'est pas dans le réseau $(int2ip $tnet) ($tname)" >&2; exit 1; }
done
domain="${LAB_F_DHCP_SERVER_DOMAIN:-}"; [ -n "$domain" ] || domain="labo.internal"
case " ${LAB_FEATURES:-} " in *" dns-server "*) dns="$LAB_IP" ;; *) dns=$(echo "${LAB_DNS:-$LAB_GATEWAY}" | tr ' ' ',' | sed 's/,/, /g') ;; esac

apt-get install -y isc-dhcp-server
{
  echo "# Généré par VM Factory"
  echo "default-lease-time 3600;"
  echo "max-lease-time 7200;"
  echo "authoritative;"
  echo "option domain-name \"$domain\";"
  echo "subnet $(int2ip $tnet) netmask $(int2ip $tmask) {"
  echo "  range $start $end;"
  echo "  option routers $tgw;"
  echo "  option domain-name-servers $dns;"
  echo "}"
  if [ "$tnet" -ne "$mynet" ]; then
    # isc-dhcp-server refuse de démarrer sans déclaration pour le réseau de sa propre carte (aucune adresse distribuée ici)
    echo "subnet $(int2ip $mynet) netmask $(int2ip $mymask) { }"
  fi
} > /etc/dhcp/dhcpd.conf
sed -i 's/^INTERFACESv4=.*/INTERFACESv4="eth0"/' /etc/default/isc-dhcp-server
systemctl enable isc-dhcp-server
systemctl restart isc-dhcp-server
echo "DHCP actif : $start - $end (réseau $(int2ip $tnet), $tname, routeur $tgw)"
