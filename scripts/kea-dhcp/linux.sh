#!/bin/bash
# Serveur DHCP Kea (AlmaLinux / Red Hat 10) : un sous-réseau /24 (celui de la VM, ou un autre servi par le relais DHCP
# de pfSense), passerelle, DNS et domaine distribués. Relancé : la configuration est réécrite avec les nouveaux paramètres.
set -euo pipefail
fail() { echo "$*"; exit 1; }
isip() { [[ "$1" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; }
net24() { echo "${1%.*}"; }   # 10.10.20.150 -> 10.10.20

nic=$(ip -4 -o route show default 2>/dev/null | awk '{print $5; exit}')
[ -n "$nic" ] || nic=$(ip -4 -o addr show scope global | awk '{print $2; exit}')
self=$(ip -4 -o addr show dev "$nic" scope global | awk '{split($4,a,"/"); print a[1]; exit}')
[ -n "$self" ] || fail "Aucune adresse IPv4 sur $nic : la VM doit avoir une adresse fixe"
own=$(net24 "$self")

start="${VMF_P_RANGE_START:-}"; [ -n "$start" ] || start="$own.100"
isip "$start" || fail "Début de plage invalide : $start"
served=$(net24 "$start")
end="${VMF_P_RANGE_END:-}"; [ -n "$end" ] || end="$served.200"
gw="${VMF_P_GATEWAY:-}"; [ -n "$gw" ] || gw="$served.1"
dns="${VMF_P_DNS:-}"; [ -n "$dns" ] || dns="$gw"
dom="${VMF_P_DOMAIN:-labo.internal}"
for v in "$end" "$gw" "$dns"; do isip "$v" || fail "Adresse invalide : $v"; done
[ "$(net24 "$end")" = "$served" ] || fail "Début ($start) et fin ($end) de plage doivent être dans le même réseau /24"
[ "${start##*.}" -le "${end##*.}" ] || fail "Le début de plage ($start) doit précéder la fin ($end)"
[[ "$dom" =~ ^[A-Za-z0-9.-]+$ ]] || fail "Nom de domaine invalide : $dom"

dnf -y install kea
conf=/etc/kea/kea-dhcp4.conf
[ -f "$conf.origine" ] || cp -p "$conf" "$conf.origine" 2>/dev/null || true
cat > "$conf" <<JSON
{
  "Dhcp4": {
    "interfaces-config": { "interfaces": [ "$nic" ] },
    "lease-database": { "type": "memfile", "persist": true, "name": "/var/lib/kea/kea-leases4.csv", "lfc-interval": 3600 },
    "valid-lifetime": 3600, "renew-timer": 900, "rebind-timer": 1800,
    "subnet4": [
      {
        "id": 1,
        "subnet": "$served.0/24",
        "pools": [ { "pool": "$start - $end" } ],
        "option-data": [
          { "name": "routers", "data": "$gw" },
          { "name": "domain-name-servers", "data": "$dns" },
          { "name": "domain-name", "data": "$dom" }
        ]
      }
    ],
    "loggers": [ { "name": "kea-dhcp4", "output-options": [ { "output": "syslog" } ], "severity": "INFO" } ]
  }
}
JSON
chown root:kea "$conf" 2>/dev/null || true
chmod 640 "$conf"
command -v restorecon >/dev/null 2>&1 && restorecon -F "$conf"
kea-dhcp4 -t "$conf" >/dev/null || { kea-dhcp4 -t "$conf"; fail "Configuration Kea refusée (voir ci-dessus)"; }
if systemctl is-active --quiet firewalld; then
  firewall-cmd -q --permanent --add-service=dhcp
  firewall-cmd -q --reload
  echo "Pare-feu : DHCP (port 67) ouvert"
fi
systemctl enable kea-dhcp4
systemctl restart kea-dhcp4
sleep 2
systemctl is-active --quiet kea-dhcp4 || fail "Kea ne démarre pas : journalctl -u kea-dhcp4"
echo "Serveur DHCP Kea actif sur $nic ($self)"
echo "Réseau servi : $served.0/24, plage $start - $end, passerelle $gw, DNS $dns, domaine $dom"
if [ "$served" != "$own" ]; then
  echo "Ce réseau n'est pas celui de la VM ($own.0/24) : activez le relais DHCP de pfSense pour $served.0/24 vers $self"
fi
echo "Baux attribués : /var/lib/kea/kea-leases4.csv"
