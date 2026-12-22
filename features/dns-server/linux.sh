#!/bin/bash
# Serveur DNS (bind9) : zone directe + redirecteur vers la passerelle (pfSense).
set -euo pipefail
zone="${LAB_F_DNS_SERVER_ZONE:-labo.internal}"
apt-get install -y bind9 bind9-utils dnsutils

cat > /etc/bind/named.conf.options <<CONF
options {
    directory "/var/cache/bind";
    recursion yes;
    allow-query { any; };
    allow-recursion { any; };
    forwarders { $LAB_GATEWAY; };
    dnssec-validation no;
    listen-on { any; };
    listen-on-v6 { none; };
};
CONF
cat > /etc/bind/named.conf.local <<CONF
zone "$zone" {
    type master;
    file "/etc/bind/db.$zone";
};
CONF
serial=$(date +%Y%m%d01)
cat > "/etc/bind/db.$zone" <<ZONE
\$TTL 3600
@   IN SOA ns1.$zone. admin.$zone. ( $serial 3600 900 604800 3600 )
@   IN NS  ns1.$zone.
ns1 IN A   $LAB_IP
$LAB_HOSTNAME IN A $LAB_IP
ZONE
named-checkconf
named-checkzone "$zone" "/etc/bind/db.$zone"
systemctl enable named
systemctl restart named
# Cette machine utilise désormais son propre DNS en premier
printf 'nameserver 127.0.0.1\nsearch %s\n' "$zone" > /etc/resolv.conf
echo "DNS actif pour la zone $zone"
