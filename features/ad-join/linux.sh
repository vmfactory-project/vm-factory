#!/bin/bash
# Jonction d'une VM Debian (poste de travail) à un domaine Active Directory (realmd + SSSD).
# Variables LAB_* fournies par l'agent lab-init. Les comptes du domaine peuvent ensuite ouvrir une session
# (ex. « administrateur » ou « administrateur@labo.internal »), leur dossier personnel est créé à la première connexion.
set -euo pipefail
domain="${LAB_F_AD_JOIN_DOMAIN:-labo.internal}"
dc="${LAB_F_AD_JOIN_DC_IP:-}"
user="${LAB_F_AD_JOIN_USER:-Administrateur}"
pass="${LAB_F_AD_JOIN_PASSWORD:-}"
[ -n "$pass" ] || { echo "Mot de passe du compte de jonction manquant"; exit 1; }

if realm list 2>/dev/null | grep -qi "domain-name: $domain"; then echo "Déjà dans le domaine $domain"; exit 0; fi

# Le contrôleur de domaine sert de DNS (indispensable pour trouver le domaine)
if [ -n "$dc" ]; then
  printf 'nameserver %s\nsearch %s\n' "$dc" "$domain" > /etc/resolv.conf
  # En DHCP, chaque renouvellement du bail réécrirait resolv.conf : on impose le contrôleur comme DNS
  if [ "${LAB_NET_MODE:-}" = "dhcp" ] && [ -f /etc/dhcp/dhclient.conf ]; then
    sed -i '/# VM Factory ad-join/d' /etc/dhcp/dhclient.conf
    printf 'supersede domain-name-servers %s; # VM Factory ad-join\nsupersede domain-search "%s"; # VM Factory ad-join\n' "$dc" "$domain" >> /etc/dhcp/dhclient.conf
  fi
fi

apt-get install -y realmd sssd sssd-tools libnss-sss libpam-sss adcli samba-common-bin oddjob oddjob-mkhomedir packagekit krb5-user dnsutils
# polkit vient d'être installé (image CLI) : l'agent bloque les redémarrages de services pendant les installations
# (policy-rc.d), donc D-Bus n'a pas rechargé sa configuration et « realm join » répondrait « Not authorized to
# perform this action ». systemctl n'est pas concerné par ce blocage.
systemctl reload dbus 2>/dev/null || true
systemctl restart polkit 2>/dev/null || true
systemctl enable --now oddjobd 2>/dev/null || true

# Le contrôleur met plusieurs minutes à être prêt : on attend (15 min au plus)
for i in $(seq 1 90); do
  dig +short -t SRV "_ldap._tcp.dc._msdcs.$domain" | grep -q . && break
  [ "$i" = 1 ] && echo "En attente du domaine $domain…"
  sleep 10
done
dig +short -t SRV "_ldap._tcp.dc._msdcs.$domain" | grep -q . || { echo "Le domaine $domain ne répond pas (DNS $dc). Le contrôleur est-il démarré ?"; exit 1; }

echo "$pass" | realm join --verbose --user="$user" "$domain"
realm permit --all

# Connexion avec le nom court (« administrateur » plutôt que « administrateur@labo.internal »), dossier /home/<nom>
conf=/etc/sssd/sssd.conf
sed -i 's/^use_fully_qualified_names.*/use_fully_qualified_names = False/; s|^fallback_homedir.*|fallback_homedir = /home/%u|' "$conf"
grep -q '^use_fully_qualified_names' "$conf" || sed -i "/^\[domain\//a use_fully_qualified_names = False" "$conf"
pam-auth-update --enable mkhomedir
# realm lance lui-même les services nss/pam/pac de SSSD : les sockets d'activation de Debian font alors doublon
# (« [FAILED] Failed to listen on sssd-nss.socket » sur la console). On les désactive.
systemctl mask sssd-nss.socket sssd-pam.socket sssd-pam-priv.socket sssd-pac.socket 2>/dev/null || true
systemctl reset-failed 'sssd-*' 2>/dev/null || true
systemctl restart sssd
# Les administrateurs du domaine peuvent utiliser sudo (mot de passe demandé), comme sur un poste d'entreprise
printf '%%admins\\ du\\ domaine ALL=(ALL:ALL) ALL\n%%domain\\ admins ALL=(ALL:ALL) ALL\n' > /etc/sudoers.d/lab-ad-admins
chmod 440 /etc/sudoers.d/lab-ad-admins
visudo -cf /etc/sudoers.d/lab-ad-admins >/dev/null || rm -f /etc/sudoers.d/lab-ad-admins

# Écran de connexion graphique : comme sur un poste d'entreprise, plus d'ouverture automatique de la session
# locale, et un champ pour saisir un compte du domaine (le compte local reste proposé).
if [ -d /etc/lightdm ]; then
  mkdir -p /etc/lightdm/lightdm.conf.d
  rm -f /etc/lightdm/lightdm.conf.d/50-lab-autologin.conf
  printf '[Seat:*]\ngreeter-show-manual-login=true\nautologin-user=\n' > /etc/lightdm/lightdm.conf.d/60-lab-ad.conf
  # La session locale a pu s'ouvrir toute seule pendant la configuration : on revient à l'écran de connexion
  systemctl restart lightdm || true
fi
echo "Machine jointe au domaine $domain"
