#!/bin/bash
# Serveur FreeIPA (AlmaLinux / Red Hat 10) : nom complet <machine>.<domaine> résolu vers l'adresse de la VM (pas
# 127.0.1.1, refusé par l'installeur), installation sans question, pare-feu. Relancé sur un serveur déjà installé :
# rien n'est refait, l'état est affiché.
set -euo pipefail
fail() { echo "$*"; exit 1; }
D=$(echo "${VMF_P_DOMAIN:-ipa.labo.internal}" | tr 'A-Z' 'a-z')
P="${VMF_P_ADMIN_PASSWORD:-P@ssw0rd}"
DNS=$(echo "${VMF_P_DNS:-oui}" | tr 'A-Z' 'a-z')
[[ "$D" =~ ^[a-z0-9-]+(\.[a-z0-9-]+)+$ ]] || fail "Nom de domaine invalide : $D (ex. ipa.labo.internal)"
[ "${#P}" -ge 8 ] || fail "Le mot de passe admin doit faire au moins 8 caractères"
case "$DNS" in oui|yes|o|y) DNS=oui ;; non|no|n) DNS=non ;; *) fail "DNS intégré : répondre oui ou non" ;; esac
R=$(echo "$D" | tr 'a-z' 'A-Z')

if [ -e /etc/ipa/default.conf ] && command -v ipactl >/dev/null 2>&1; then
  echo "FreeIPA est déjà installé sur cette VM :"
  ipactl status || true
  exit 0
fi

mem=$(awk '/MemTotal/{print int($2/1024)}' /proc/meminfo)
[ "$mem" -ge 3300 ] || fail "Mémoire insuffisante (${mem} Mo) : FreeIPA demande 4 Go. Éteindre la VM, bouton Ressources, mémoire 4096 Mo, puis relancer."

nic=$(ip -4 -o route show default 2>/dev/null | awk '{print $5; exit}')
IP=$(ip -4 -o addr show dev "${nic:-eth0}" scope global 2>/dev/null | awk '{split($4,a,"/"); print a[1]; exit}')
[ -n "$IP" ] || fail "Aucune adresse IPv4 : la VM doit avoir une adresse fixe"
SHORT=$(hostname -s | tr 'A-Z' 'a-z')   # FreeIPA refuse les majuscules
FQDN="$SHORT.$D"
[ "${#FQDN}" -le 64 ] || fail "Nom complet trop long : $FQDN"

# Nom complet : FreeIPA exige qu'il désigne l'adresse réelle de la VM
sed -i "/[[:space:]]$SHORT\([[:space:]]\|$\)/Id" /etc/hosts
echo "$IP $FQDN $SHORT" >> /etc/hosts
hostnamectl set-hostname "$FQDN"
echo "Nom complet de la VM : $FQDN ($IP)"

pk=(ipa-server)
[ "$DNS" = oui ] && pk+=(ipa-server-dns)
dnf -y install "${pk[@]}"

args=(-U --domain "$D" --realm "$R" --hostname "$FQDN" --ip-address "$IP" --ds-password "$P" --admin-password "$P" --no-host-dns)
if [ "$DNS" = oui ]; then
  # DNS intégré : les noms extérieurs sont demandés au DNS actuel de la VM (pfSense)
  args+=(--setup-dns --auto-forwarders --auto-reverse --allow-zone-overlap --no-dnssec-validation)
fi
echo "Installation de FreeIPA (domaine $D, royaume $R, DNS intégré : $DNS) : 10 à 20 minutes…"
ipa-server-install "${args[@]}"

if systemctl is-active --quiet firewalld; then
  svc=(freeipa-4)
  firewall-cmd --get-services | tr ' ' '\n' | grep -qx freeipa-4 || svc=(freeipa-ldap freeipa-ldaps http https kerberos kpasswd ntp)
  [ "$DNS" = oui ] && svc+=(dns)
  for s in "${svc[@]}"; do firewall-cmd -q --permanent --add-service="$s"; done
  firewall-cmd -q --reload
  echo "Pare-feu : services ${svc[*]} ouverts"
fi

if echo "$P" | kinit admin >/dev/null && ipa user-show admin >/dev/null; then echo "Connexion Kerberos du compte admin : OK"
else echo "Attention : la connexion du compte admin n'a pas pu être vérifiée (ipactl status)"; fi
kdestroy -A >/dev/null 2>&1 || true
echo
echo "Serveur FreeIPA prêt."
echo "  Nom complet du serveur : $FQDN   (à indiquer dans « Client FreeIPA »)"
echo "  Adresse                : $IP"
echo "  Interface web          : https://$FQDN/  (compte admin)"
echo "  Depuis un poste, le nom doit être connu : soit utiliser $IP comme DNS (DNS intégré), soit ajouter"
echo "  la ligne « $IP $FQDN » au fichier hosts du poste."
