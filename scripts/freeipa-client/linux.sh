#!/bin/bash
# Client FreeIPA (AlmaLinux / Red Hat 10) : le serveur est désigné par son nom complet (celui de son certificat) et son
# adresse, sans dépendre du DNS ; la VM prend le nom <machine>.<domaine>. Relancé sur une VM déjà inscrite : rien n'est refait.
set -euo pipefail
fail() { echo "$*"; exit 1; }
SIP="${VMF_P_SERVER_IP:-}"
SNAME=$(echo "${VMF_P_SERVER_NAME:-}" | tr 'A-Z' 'a-z')
P="${VMF_P_ADMIN_PASSWORD:-P@ssw0rd}"
[[ "$SIP" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || fail "Adresse IP du serveur FreeIPA invalide : $SIP"
[[ "$SNAME" =~ ^[a-z0-9-]+(\.[a-z0-9-]+){2,}$ ]] || fail "Nom complet du serveur invalide : $SNAME (ex. alma1.ipa.labo.internal)"
D="${SNAME#*.}"
R=$(echo "$D" | tr 'a-z' 'A-Z')

if [ -e /etc/ipa/default.conf ]; then
  echo "Cette VM est déjà inscrite dans un domaine FreeIPA :"
  grep -E '^(domain|server|realm)' /etc/ipa/default.conf || true
  exit 0
fi

nic=$(ip -4 -o route show default 2>/dev/null | awk '{print $5; exit}')
IP=$(ip -4 -o addr show dev "${nic:-eth0}" scope global 2>/dev/null | awk '{split($4,a,"/"); print a[1]; exit}')
[ -n "$IP" ] || fail "Aucune adresse IPv4 sur la VM"
SHORT=$(hostname -s | tr 'A-Z' 'a-z')   # FreeIPA refuse les majuscules
FQDN="$SHORT.$D"
timeout 5 bash -c "</dev/tcp/$SIP/443" 2>/dev/null || fail "Le serveur FreeIPA $SIP ne répond pas (port 443) : vérifier son adresse, qu'il est allumé et que son installation est terminée"

sed -i "/[[:space:]]$SHORT\([[:space:]]\|$\)/Id; /[[:space:]]${SNAME//./\\.}\([[:space:]]\|$\)/Id" /etc/hosts
echo "$IP $FQDN $SHORT" >> /etc/hosts
echo "$SIP $SNAME ${SNAME%%.*}" >> /etc/hosts
hostnamectl set-hostname "$FQDN"
echo "Nom complet de la VM : $FQDN ; serveur $SNAME ($SIP), domaine $D"

dnf -y install ipa-client
ipa-client-install -U --server "$SNAME" --domain "$D" --realm "$R" --hostname "$FQDN" \
  --principal admin --password "$P" --mkhomedir --force-join
echo "Inscription réussie. Test : id admin"
id admin || true
