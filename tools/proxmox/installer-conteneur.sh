#!/bin/bash
# Installe VM Factory dans un conteneur LXC Debian 13, sur CE nœud Proxmox VE (étape 2f).
#
# Ce script n'est pas lancé tel quel : tools/proxmox/paquet-conteneur.sh l'assemble avec le serveur compilé dans
# un seul fichier, paquets/vmfactory-conteneur-<version>.sh. Copiez ce fichier sur le nœud, puis, EN ROOT :
#
#   bash vmfactory-conteneur-<version>.sh                          installation (questions posées une à une)
#   bash vmfactory-conteneur-<version>.sh --mettre-a-jour <CTID>   mise à jour du conteneur <CTID> (données gardées)
#   bash vmfactory-conteneur-<version>.sh --nom <CTID> <nom>       donne un nom à la page (ex. vmfactory.maison.internal) :
#                                                                  nouveau certificat, donc NOUVELLE empreinte
#   bash vmfactory-conteneur-<version>.sh --tailscale <CTID>       relie le conteneur à Tailscale (accès à distance,
#                                                                  nœuds sur d'autres réseaux, adresse https://….ts.net)
#   bash vmfactory-conteneur-<version>.sh --sans-tailscale <CTID>  retire Tailscale du conteneur
#
# Ce que fait l'installation :
#   - télécharge le modèle Debian 13 de Proxmox s'il n'est pas déjà là ;
#   - crée un conteneur NON privilégié (1 cœur, 512 Mo, 4 Go), adresse FIXE, démarrage avec le nœud ;
#   - y applique les mises à jour de Debian et active les mises à jour de sécurité automatiques ;
#   - y installe le serveur VM Factory comme service (compte système « vmfactory », sans droits root),
#     joignable en HTTPS sur le port 443 de son adresse (https://<adresse>/, sans numéro de port) et sur le port
#     8443, connexion obligatoire ;
#   - affiche l'adresse, l'empreinte du certificat et le CODE DE PREMIÈRE CONNEXION ;
#   - si demandé : un nom pour la page, et Tailscale dans le conteneur.
# Rien n'est modifié sur le nœud en dehors du nouveau conteneur et du modèle Debian téléchargé (avec Tailscale : deux
# lignes ajoutées à /etc/pve/lxc/<CTID>.conf, qui autorisent l'interface VPN du conteneur).
# Tout retirer : sur le nœud, pct stop <CTID> puis pct destroy <CTID> ; supprimer ce paquet de /root.
#
# Réalisé par Julien CHATILLON et François FERMENT.
set -Eeuo pipefail

OPT=/opt/vmfactory
DATA=/var/lib/vmfactory
PORT=8443

die() { echo; echo "ÉCHEC : $*" >&2; exit 1; }
# Tout arrêt imprévu dit où il a eu lieu (au lieu de s'arrêter sans un mot)
trap 'echo "ÉCHEC inattendu (ligne $LINENO) : l'\''installation s'\''arrête. Envoyez ce message et les lignes au-dessus." >&2' ERR
step() { echo; echo "== $*"; }
ask() { # ask VARIABLE "question" "valeur proposée" (fin de saisie = valeur proposée)
  local answer=""
  if [ -n "${3:-}" ]; then read -r -p "$2 [$3] : " answer || true; else read -r -p "$2 : " answer || true; fi
  printf -v "$1" '%s' "${answer:-${3:-}}"
}
ip2int() { local IFS=. a b c d; read -r a b c d <<< "$1"; echo $(( (a << 24) | (b << 16) | (c << 8) | d )); }
int2ip() { echo "$(( ($1 >> 24) & 255 )).$(( ($1 >> 16) & 255 )).$(( ($1 >> 8) & 255 )).$(( $1 & 255 ))"; }
maskint() { echo $(( (0xFFFFFFFF << (32 - $1)) & 0xFFFFFFFF )); }
valid_ip() { # a.b.c.d (chaque nombre de 0 à 255)
  local IFS=. n
  [[ $1 =~ ^(0|[1-9][0-9]{0,2})(\.(0|[1-9][0-9]{0,2})){3}$ ]] || return 1
  for n in $1; do [ "$n" -le 255 ] || return 1; done
}

# --- Charge utile : serveur compilé et fichiers du projet, à la fin de ce fichier ---
SELF=$(readlink -f "$0")
LINE=$(awk '/^__CHARGE_UTILE__$/ { print NR + 1; exit }' "$SELF")
[ -n "$LINE" ] || die "ce script doit être lancé depuis le paquet fabriqué par tools/proxmox/paquet-conteneur.sh (paquets/vmfactory-conteneur-<version>.sh)."
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
tail -n +"$LINE" "$SELF" | tar -xzf - -C "$TMP" || die "paquet abîmé : refaites-le et recopiez-le."
VERSION=$(cat "$TMP/VERSION")
tar -C "$TMP" -czf "$TMP/projet.tar.gz" projet

echo "VM Factory $VERSION — installation dans un conteneur Proxmox"

# --- Vérifications ---
[ "$(id -u)" = 0 ] || die "lancez ce script en root (Shell du nœud dans l'interface de Proxmox, ou ssh root@…)."
for c in pct pveam pvesh pvesm; do command -v "$c" >/dev/null || die "commande $c absente : ce script se lance sur un nœud Proxmox VE."; done
[ "$(uname -m)" = x86_64 ] || die "seuls les nœuds x86_64 (amd64) sont pris en charge."

# ct : commande dans le conteneur ; un échec est expliqué (commande et code). ctq : la même, sans message (tests).
# (grep sans -q dans les tubes : avec pipefail, -q peut faire échouer la commande qui écrit.)
# Langue neutre : celle du nœud n'existe pas dans le conteneur (sinon « locale: Cannot set LC_… »).
ctq() { pct exec "$CTID" -- env LANG=C.UTF-8 LC_ALL=C.UTF-8 "$@"; }
ct() {
  local rc=0
  pct exec "$CTID" -- env LANG=C.UTF-8 LC_ALL=C.UTF-8 "$@" || rc=$?
  [ "$rc" = 0 ] || echo "Commande en échec dans le conteneur $CTID (code $rc) : $*" >&2
  return "$rc"
}

# Installe les fichiers de VM Factory dans le conteneur (installation et mise à jour)
push_files() {
  ct mkdir -p "$OPT/projet"
  pct push "$CTID" "$TMP/vmf-serveur" "$OPT/vmf-serveur.new" --perms 0755
  ct mv -f "$OPT/vmf-serveur.new" "$OPT/vmf-serveur"
  pct push "$CTID" "$TMP/projet.tar.gz" /tmp/vmf-projet.tar.gz --perms 0644
  ct rm -rf "$OPT/projet"
  ct tar -xzf /tmp/vmf-projet.tar.gz -C "$OPT" --no-same-owner
  ct rm -f /tmp/vmf-projet.tar.gz
  ct chown -R root:root "$OPT"
  ct chmod -R go-w "$OPT"
}

# Attend que le service réponde ; si le bac à sable de systemd n'est pas permis dans ce conteneur, il est allégé.
wait_service() {
  local i
  for i in $(seq 1 20); do
    sleep 1
    if ctq systemctl is-active --quiet vmfactory && ctq bash -c "exec 3<>/dev/tcp/127.0.0.1/$PORT" 2>/dev/null; then return 0; fi
  done
  if ctq journalctl -u vmfactory -n 30 -o cat 2>/dev/null | grep -E "NAMESPACE|226" >/dev/null; then
    echo "Le conteneur refuse certaines protections de systemd : elles sont retirées (le service reste sans droits root)."
    ct mkdir -p /etc/systemd/system/vmfactory.service.d
    printf '[Service]\nProtectSystem=no\nProtectHome=no\nPrivateTmp=no\nPrivateDevices=no\nProtectKernelTunables=no\nProtectControlGroups=no\nRestrictNamespaces=no\n' > "$TMP/sansbac.conf"
    pct push "$CTID" "$TMP/sansbac.conf" /etc/systemd/system/vmfactory.service.d/sans-bac-a-sable.conf --perms 0644
    ct systemctl daemon-reload
    ct systemctl restart vmfactory
    for i in $(seq 1 15); do
      sleep 1
      if ctq systemctl is-active --quiet vmfactory && ctq bash -c "exec 3<>/dev/tcp/127.0.0.1/$PORT" 2>/dev/null; then return 0; fi
    done
  fi
  echo "Le service ne répond pas. Ses derniers messages :"
  ct journalctl -u vmfactory -n 20 -o cat || true
  die "service vmfactory arrêté (détails ci-dessus)."
}

valid_name() { [[ ${#1} -le 253 && $1 =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$ ]]; }

# Service systemd de VM Factory ; $1 = adresses et noms du certificat (séparés par des virgules).
# Le port 443 n'est ouvert que sur l'adresse locale du conteneur : Tailscale (« serve ») a le sien sur son adresse.
write_unit() {
  cat > "$TMP/vmfactory.service" <<EOF
[Unit]
Description=VM Factory (édition perso)
After=network-online.target
Wants=network-online.target

[Service]
User=vmfactory
Group=vmfactory
WorkingDirectory=$DATA
ExecStart=$OPT/vmf-serveur -donnees $DATA -ecoute :$PORT,$IP:443 -projet $OPT/projet -noms $1
# port 443 sans droits root : seulement la permission d'ouvrir les ports sous 1024
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
Restart=on-failure
RestartSec=5
UMask=0077
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
RestrictNamespaces=yes
ReadWritePaths=$DATA

[Install]
WantedBy=multi-user.target
EOF
  pct push "$CTID" "$TMP/vmfactory.service" /etc/systemd/system/vmfactory.service --perms 0644
  ct systemctl daemon-reload
}

# Conteneur démarré et réseau prêt (après un démarrage ou un redémarrage)
wait_ct() {
  local i
  for i in $(seq 1 60); do
    if ctq bash -c 'ip -4 route | grep -q "^default"' 2>/dev/null; then sleep 2; return 0; fi
    sleep 1
  done
  die "le conteneur $CTID ne démarre pas (voir son journal dans l'interface de Proxmox)."
}

# Adresse Tailscale de la page (vide si Tailscale n'est pas installé ou pas connecté)
ts_name() {
  ctq tailscale status --json 2>/dev/null | awk '/"Self":/ { s = 1 } s && /"DNSName"/ { gsub(/[",]/, "", $2); sub(/\.$/, "", $2); print $2; exit }' || true
}

# Relie le conteneur à Tailscale : interface VPN autorisée, paquet officiel, connexion, puis « tailscale serve »
# (https://<nom>.<réseau>.ts.net, certificat reconnu par les navigateurs, géré par Tailscale).
enable_tailscale() {
  local conf=/etc/pve/lxc/$CTID.conf
  local l1='lxc.cgroup2.devices.allow: c 10:200 rwm' l2='lxc.mount.entry: /dev/net/tun dev/net/tun none bind,create=file'
  step "Tailscale dans le conteneur $CTID"
  if ! grep -qxF "$l1" "$conf"; then
    echo "Autorisation de l'interface VPN (/dev/net/tun) dans $conf, puis redémarrage du conteneur…"
    # avant la première section d'instantané ([nom]) s'il y en a : sinon les lignes ne s'appliqueraient qu'à l'instantané
    awk -v l1="$l1" -v l2="$l2" '/^\[/ && !d { print l1; print l2; d = 1 } { print } END { if (!d) { print l1; print l2 } }' "$conf" > "$TMP/ct.conf"
    cat "$TMP/ct.conf" > "$conf"
    if pct status "$CTID" | grep running >/dev/null; then pct reboot "$CTID"; else pct start "$CTID"; fi
    wait_ct
  fi
  ctq test -c /dev/net/tun || die "l'interface /dev/net/tun n'apparaît pas dans le conteneur $CTID."
  if ! ctq bash -c 'command -v tailscale' >/dev/null 2>&1; then
    echo "Installation de Tailscale (dépôt officiel pkgs.tailscale.com)…"
    ct bash -c 'export DEBIAN_FRONTEND=noninteractive; . /etc/os-release
      apt-get update -q && apt-get install -y -q curl ca-certificates &&
      curl -fsSL "https://pkgs.tailscale.com/stable/debian/$VERSION_CODENAME.noarmor.gpg" -o /usr/share/keyrings/tailscale-archive-keyring.gpg &&
      curl -fsSL "https://pkgs.tailscale.com/stable/debian/$VERSION_CODENAME.tailscale-keyring.list" -o /etc/apt/sources.list.d/tailscale.list &&
      apt-get update -q && apt-get install -y -q tailscale &&
      echo "Unattended-Upgrade::Origins-Pattern { \"origin=Tailscale\"; };" > /etc/apt/apt.conf.d/52vmfactory-tailscale' \
      || die "installation de Tailscale impossible (le conteneur a-t-il accès à Internet ?)."
  fi
  ct systemctl enable --now tailscaled
  if ! ctq tailscale status >/dev/null 2>&1; then
    echo
    echo "Connexion à votre réseau Tailscale : OUVREZ LE LIEN qui va s'afficher dans votre navigateur, et connectez-vous."
    echo "(le script attend jusqu'à 15 minutes)"
    ctq tailscale up --hostname="$(ctq hostname)" --timeout=15m \
      || { echo "ATTENTION : connexion à Tailscale non faite. Pour réessayer : bash $SELF --tailscale $CTID"; return 0; }
  fi
  echo "Conteneur connecté à Tailscale : $(ctq tailscale ip -4 2>/dev/null | head -n 1)"
  echo "Publication de la page sur Tailscale (https, certificat fourni par Tailscale)…"
  if ctq timeout 120 tailscale serve --bg "https+insecure://localhost:$PORT" >/dev/null 2>&1; then
    echo "Page publiée sur Tailscale."
  else
    echo "ATTENTION : la page n'est pas publiée sur Tailscale. Dans la console Tailscale (page DNS), activez « MagicDNS »"
    echo "  et « HTTPS Certificates », puis relancez : bash $SELF --tailscale $CTID"
    echo "  En attendant, la page reste accessible par l'adresse Tailscale du conteneur, port $PORT."
  fi
}

# Retire Tailscale du conteneur : publication arrêtée, déconnexion, paquet et dépôt retirés, interface VPN retirée.
disable_tailscale() {
  local conf=/etc/pve/lxc/$CTID.conf
  step "Retrait de Tailscale du conteneur $CTID"
  if ctq bash -c 'command -v tailscale' >/dev/null 2>&1; then
    ctq tailscale serve reset >/dev/null 2>&1 || true
    ctq tailscale logout >/dev/null 2>&1 || true
    ct bash -c 'export DEBIAN_FRONTEND=noninteractive; apt-get purge -y -q tailscale &&
      rm -f /etc/apt/sources.list.d/tailscale.list /usr/share/keyrings/tailscale-archive-keyring.gpg /etc/apt/apt.conf.d/52vmfactory-tailscale &&
      rm -rf /var/lib/tailscale && apt-get autoremove -y -q && apt-get update -q' || die "retrait du paquet Tailscale impossible (voir ci-dessus)."
    echo "Tailscale désinstallé du conteneur."
  else
    echo "Tailscale n'est pas installé dans ce conteneur."
  fi
  if grep -q '^lxc.cgroup2.devices.allow: c 10:200 rwm$' "$conf"; then
    grep -vxF -e 'lxc.cgroup2.devices.allow: c 10:200 rwm' -e 'lxc.mount.entry: /dev/net/tun dev/net/tun none bind,create=file' "$conf" > "$TMP/ct.conf" || true
    cat "$TMP/ct.conf" > "$conf"
    echo "Interface VPN retirée de $conf ; redémarrage du conteneur…"
    pct reboot "$CTID"
    wait_ct
    wait_service
  fi
  echo "Dans la console Tailscale (page Machines), supprimez aussi la machine « $(ctq hostname) » : elle y reste, déconnectée."
}

show_access() { # adresse, empreinte, code
  local fp code
  fp=$(ctq journalctl -u vmfactory -o cat 2>/dev/null | sed -n 's/^Empreinte du certificat : //p' | tail -n 1)
  code=$(ctq cat "$DATA/code-premiere-connexion" 2>/dev/null || true)
  echo
  echo "================================================================================"
  echo " VM Factory $VERSION est prêt dans le conteneur $CTID."
  echo
  local ts
  ts=$(ts_name)
  local p=":$PORT"
  if [ -n "${1:-}" ] && ctq bash -c "exec 3<>/dev/tcp/$1/443" 2>/dev/null; then p=""; fi
  [ -n "${1:-}" ] && echo " Adresse : https://$1$p/"
  [ -n "${2:-}" ] && echo " Avec son nom : https://$2$p/   (une fois ce nom déclaré dans votre DNS ou votre fichier hosts)"
  if [ -n "${1:-}" ] && [ -n "$p" ]; then echo "   (port 443 indisponible : adresse avec :$PORT ; détails : pct exec $CTID -- journalctl -u vmfactory)"; fi
  if [ -n "$ts" ] && ctq tailscale serve status 2>/dev/null | grep -F ":$PORT" >/dev/null; then
    echo " Par Tailscale : https://$ts/   (certificat reconnu par le navigateur, aucune empreinte à comparer)"
  fi
  echo " Empreinte du certificat (à comparer dans le navigateur) :"
  echo "   ${fp:-(introuvable : pct exec $CTID -- journalctl -u vmfactory | grep Empreinte)}"
  if [ -n "$code" ]; then
    echo
    echo " CODE DE PREMIÈRE CONNEXION : $code"
    echo "   La page le demande pour créer votre compte. Pour le revoir :"
    echo "   pct exec $CTID -- cat $DATA/code-premiere-connexion"
  fi
  echo "================================================================================"
}

# --- Options sur un conteneur existant ---
existing() { # existing CTID : contrôles communs, et réglages actuels du conteneur
  CTID=$1
  [[ $CTID =~ ^[0-9]+$ ]] || die "indiquez le numéro du conteneur (ex. 120)."
  pct status "$CTID" >/dev/null 2>&1 || die "conteneur $CTID introuvable sur ce nœud."
  pct status "$CTID" | grep running >/dev/null || { step "Démarrage du conteneur $CTID"; pct start "$CTID"; wait_ct; }
  ctq test -x "$OPT/vmf-serveur" || die "le conteneur $CTID ne contient pas VM Factory ($OPT/vmf-serveur)."
  IP=$(ctq hostname -I 2>/dev/null | awk '{print $1}')
  HOST=$(ctq hostname)
  NAME=$(ctq sed -n 's/^ExecStart=.* -noms //p' /etc/systemd/system/vmfactory.service 2>/dev/null | tr ',' '\n' | grep -E '[a-z]' | grep -vx -- "$HOST" | head -n 1 || true)
}
case "${1:-}" in
  --mettre-a-jour)
    existing "${2:-}"
    step "Mise à jour de VM Factory vers $VERSION (données gardées : comptes, serveurs, dispositions)"
    ct systemctl stop vmfactory
    push_files
    write_unit "$IP,$HOST${NAME:+,$NAME}"
    ct systemctl start vmfactory
    wait_service
    show_access "$IP" "$NAME"
    exit 0 ;;
  --nom)
    existing "${2:-}"
    NAME=$(printf '%s' "${3:-}" | tr 'A-Z' 'a-z')
    valid_name "$NAME" || die "nom invalide : « ${3:-} » (ex. vmfactory.maison.internal : minuscules, chiffres, tirets et points)."
    step "Nom de la page : $NAME"
    echo "Le certificat est recréé avec ce nom : son EMPREINTE CHANGE, et le navigateur vous redemandera de l'accepter."
    ask OK "Continuer ? (oui/non)" "oui"
    [ "$OK" = oui ] || die "rien n'a été modifié."
    write_unit "$IP,$HOST,$NAME"
    ct systemctl stop vmfactory
    ct rm -f "$DATA/certificat.pem" "$DATA/cle.pem"
    ct systemctl start vmfactory
    wait_service
    show_access "$IP" "$NAME"
    echo
    echo "Déclarez ensuite ce nom avec l'adresse $IP : pfSense (Services > DNS Resolver > Host Overrides), Pi-hole ou"
    echo "AdGuard Home (enregistrement DNS local), ou une ligne « $IP $NAME » dans le fichier hosts de chaque PC."
    exit 0 ;;
  --tailscale)
    existing "${2:-}"
    enable_tailscale
    show_access "$IP" "$NAME"
    exit 0 ;;
  --sans-tailscale)
    existing "${2:-}"
    disable_tailscale
    show_access "$IP" "$NAME"
    exit 0 ;;
  "") ;;
  *) die "option inconnue : $1 (options : --mettre-a-jour <CTID>, --nom <CTID> <nom>, --tailscale <CTID>, --sans-tailscale <CTID>)" ;;
esac

# --- Questions ---
step "Réglages du conteneur (Entrée = valeur proposée entre crochets)"
NEXT=$(pvesh get /cluster/nextid 2>/dev/null || echo 120)
while :; do
  ask CTID "Numéro du conteneur" "$NEXT"
  [[ $CTID =~ ^[0-9]+$ ]] && [ "$CTID" -ge 100 ] || { echo "  Un nombre à partir de 100."; continue; }
  if pct status "$CTID" >/dev/null 2>&1 || qm status "$CTID" >/dev/null 2>&1; then echo "  Le numéro $CTID est déjà pris."; continue; fi
  break
done
while :; do
  ask HOST "Nom du conteneur" "vmfactory"
  [[ $HOST =~ ^[a-z][a-z0-9-]{0,61}[a-z0-9]$ ]] && break
  echo "  Minuscules, chiffres et tirets (ex. vmfactory)."
done

mapfile -t STORES < <(pvesm status -content rootdir 2>/dev/null | awk 'NR > 1 && $3 == "active" { print $1 }')
[ "${#STORES[@]}" -gt 0 ] || die "aucun stockage actif n'accepte les conteneurs (Centre de données > Stockage > Contenu : « Conteneur »)."
DEF=${STORES[0]}; for s in "${STORES[@]}"; do [ "$s" = local-lvm ] && DEF=local-lvm; done
echo "  Stockages possibles : ${STORES[*]}"
while :; do
  ask STORE "Stockage du disque du conteneur (4 Go)" "$DEF"
  printf '%s\n' "${STORES[@]}" | grep -x -- "$STORE" >/dev/null && break
  echo "  Choisissez un des stockages listés."
done

mapfile -t BRIDGES < <(ls /sys/class/net | grep -E '^vmbr[0-9]+$' || true)
[ "${#BRIDGES[@]}" -gt 0 ] || die "aucun pont réseau (vmbr…) sur ce nœud."
echo "  Ponts réseau : ${BRIDGES[*]}  (vmbr0 = en général le réseau de la box ; un autre pont pour un réseau derrière un pfSense)"
while :; do
  ask BRIDGE "Pont réseau du conteneur" "${BRIDGES[0]}"
  printf '%s\n' "${BRIDGES[@]}" | grep -x -- "$BRIDGE" >/dev/null && break
  echo "  Choisissez un des ponts listés."
done
ask VLAN "Numéro de VLAN (vide : aucun)" ""
[ -z "$VLAN" ] || [[ $VLAN =~ ^[0-9]+$ && $VLAN -ge 1 && $VLAN -le 4094 ]] || die "VLAN : un nombre de 1 à 4094."

# Réseau du pont sur le nœud (s'il y a une adresse) : sert d'exemple, de masque et de passerelle proposés.
NODE_CIDR=$(ip -4 -o addr show dev "$BRIDGE" 2>/dev/null | awk '{print $4; exit}')
NODE_GW=$(ip -4 route show default dev "$BRIDGE" 2>/dev/null | awk '{print $3; exit}')
DEF_MASK=24; NET_HINT=""
if [ -n "$NODE_CIDR" ]; then
  DEF_MASK=${NODE_CIDR#*/}
  NET_HINT="$(int2ip $(( $(ip2int "${NODE_CIDR%/*}") & $(maskint "$DEF_MASK") )))/$DEF_MASK"
  echo "  Le pont $BRIDGE est sur le réseau $NET_HINT (adresse du nœud : ${NODE_CIDR%/*}${NODE_GW:+, passerelle : $NODE_GW})."
  echo "  Choisissez une adresse LIBRE de ce réseau, hors de la plage DHCP de votre box ou de votre pfSense."
else
  echo "  Le nœud n'a pas d'adresse sur $BRIDGE : indiquez une adresse libre du réseau de ce pont, avec son masque"
  echo "  (ex. 10.0.20.50/24 si le pfSense de ce réseau est en 10.0.20.1), hors de sa plage DHCP."
fi
while :; do
  ask CIDR "Adresse du conteneur (masque facultatif, /$DEF_MASK par défaut)" ""
  [[ $CIDR == */* ]] || CIDR="$CIDR/$DEF_MASK"
  IP=${CIDR%/*}; MASK=${CIDR#*/}
  if ! valid_ip "$IP" || ! [[ $MASK =~ ^[0-9]+$ ]] || [ "$MASK" -lt 8 ] || [ "$MASK" -gt 30 ]; then
    echo "  Adresse invalide : 4 nombres de 0 à 255 séparés par des points, avec ou sans masque (ex. ${NET_HINT:+une adresse de $NET_HINT, }192.0.2.50 ou 192.0.2.50/24)."
    continue
  fi
  NETADDR=$(( $(ip2int "$IP") & $(maskint "$MASK") ))
  BCAST=$(( NETADDR | (~$(maskint "$MASK") & 0xFFFFFFFF) ))
  if [ "$(ip2int "$IP")" = "$NETADDR" ] || [ "$(ip2int "$IP")" = "$BCAST" ]; then
    echo "  $IP est l'adresse du réseau ou de diffusion de $(int2ip "$NETADDR")/$MASK : choisissez une autre adresse."; continue
  fi
  if [ -n "$NODE_CIDR" ] && [ "$IP" = "${NODE_CIDR%/*}" ]; then echo "  $IP est l'adresse du nœud lui-même : choisissez-en une autre."; continue; fi
  if [ -n "$NET_HINT" ] && [ "$(int2ip "$NETADDR")/$MASK" != "$NET_HINT" ]; then
    echo "  ATTENTION : $CIDR n'est pas dans le réseau du pont $BRIDGE ($NET_HINT)."
    ask OK "Garder cette adresse quand même ? (oui/non)" "non"
    [ "$OK" = oui ] || continue
  fi
  break
done
echo "  Adresse retenue : $IP, masque /$MASK (réseau $(int2ip "$NETADDR")/$MASK)."
DEF_GW=""
if [ -n "$NODE_GW" ] && [ $(( $(ip2int "$NODE_GW") & $(maskint "$MASK") )) = "$NETADDR" ]; then DEF_GW=$NODE_GW; fi
while :; do
  ask GW "Passerelle (la box, ou l'adresse du pfSense sur ce réseau)" "$DEF_GW"
  if ! valid_ip "$GW"; then echo "  Adresse invalide (ex. l'adresse de votre box)."; continue; fi
  if [ $(( $(ip2int "$GW") & $(maskint "$MASK") )) != "$NETADDR" ]; then
    echo "  La passerelle doit être dans le même réseau que le conteneur ($(int2ip "$NETADDR")/$MASK)."; continue
  fi
  [ "$GW" != "$IP" ] || { echo "  La passerelle ne peut pas être l'adresse du conteneur."; continue; }
  break
done
while :; do
  ask DNS "Serveur DNS" "$GW"
  valid_ip "$DNS" && break
  echo "  Adresse invalide (en général, la même que la passerelle)."
done
echo "  Facultatif : un nom pour la page (ex. vmfactory.maison.internal). Il faudra le déclarer ensuite dans votre DNS"
echo "  (pfSense, Pi-hole, AdGuard…) ou dans le fichier hosts de vos PC. Entrée = pas de nom (adresse seule)."
while :; do
  ask NAME "Nom de la page" ""
  NAME=$(printf '%s' "$NAME" | tr 'A-Z' 'a-z')
  { [ -z "$NAME" ] || valid_name "$NAME"; } && break
  echo "  Nom invalide : minuscules, chiffres, tirets et points (ex. vmfactory.maison.internal)."
done
echo "  Tailscale dans le conteneur : accès à distance par une adresse https://….ts.net (certificat reconnu), et accès"
echo "  aux nœuds situés sur d'autres réseaux par leur adresse Tailscale. Il faut un compte Tailscale."
while :; do
  ask TS "Relier ce conteneur à Tailscale ? (oui/non)" "non"
  { [ "$TS" = oui ] || [ "$TS" = non ]; } && break
done
if ping -c 1 -W 1 "$IP" >/dev/null 2>&1; then
  echo "  ATTENTION : l'adresse $IP répond déjà au ping : un autre appareil l'utilise peut-être."
  ask OK "Continuer quand même ? (oui/non)" "non"
  [ "$OK" = oui ] || die "installation annulée (rien n'a été créé)."
fi

NET="name=eth0,bridge=$BRIDGE,ip=$CIDR,gw=$GW"
[ -z "$VLAN" ] || NET="$NET,tag=$VLAN"
echo
echo "Récapitulatif : conteneur $CTID « $HOST », disque $STORE (4 Go), 1 cœur, 512 Mo,"
echo "  réseau $BRIDGE${VLAN:+ (VLAN $VLAN)}, adresse $CIDR, passerelle $GW, DNS $DNS, démarrage avec le nœud."
echo "  Nom de la page : ${NAME:-aucun}. Tailscale : $TS."
ask OK "Créer le conteneur ? (oui/non)" "oui"
[ "$OK" = oui ] || die "installation annulée (rien n'a été créé)."

# --- Modèle Debian 13 ---
step "Modèle Debian 13"
mapfile -t TSTORES < <(pvesm status -content vztmpl 2>/dev/null | awk 'NR > 1 && $3 == "active" { print $1 }')
[ "${#TSTORES[@]}" -gt 0 ] || die "aucun stockage n'accepte les modèles de conteneur (contenu « Modèle de conteneur »)."
TSTORE=${TSTORES[0]}; for s in "${TSTORES[@]}"; do [ "$s" = local ] && TSTORE=local; done
TPL=$(pveam list "$TSTORE" 2>/dev/null | awk '{print $1}' | grep -E '/debian-13-standard_.*_amd64\.tar\.(zst|gz|xz)$' | sort -V | tail -n 1 || true)
if [ -z "$TPL" ]; then
  pveam update >/dev/null || die "impossible de mettre à jour la liste des modèles (le nœud a-t-il accès à Internet ?)."
  TNAME=$(pveam available --section system | awk '{print $2}' | grep -E '^debian-13-standard_.*_amd64\.tar\.(zst|gz|xz)$' | sort -V | tail -n 1 || true)
  [ -n "$TNAME" ] || die "modèle Debian 13 introuvable dans la liste de Proxmox."
  echo "Téléchargement de $TNAME dans $TSTORE…"
  pveam download "$TSTORE" "$TNAME" || die "téléchargement du modèle impossible."
  TPL="$TSTORE:vztmpl/$TNAME"
fi
echo "Modèle : $TPL"

# --- Conteneur ---
step "Création du conteneur $CTID"
pct create "$CTID" "$TPL" --hostname "$HOST" --cores 1 --memory 512 --swap 256 --rootfs "$STORE:4" \
  --net0 "$NET" --nameserver "$DNS" --unprivileged 1 --features nesting=1 --onboot 1 \
  --tags vmfactory --description "VM Factory (édition perso) — https://$IP:$PORT/" \
  || die "création du conteneur impossible (voir le message ci-dessus)."
pct start "$CTID"
echo "Attente du réseau…"
ok=0
for i in $(seq 1 30); do
  if ctq ping -c 1 -W 1 "$GW" >/dev/null 2>&1; then ok=1; break; fi
  sleep 1
done
if [ "$ok" != 1 ]; then
  echo "ATTENTION : le conteneur ne joint pas sa passerelle $GW (pont, VLAN ou adresse à vérifier)."
  echo "  Sans réseau, les mises à jour de Debian échoueront et la page ne sera pas joignable."
  ask OK "Continuer quand même ? (non = arrêter et supprimer ce conteneur)" "non"
  if [ "$OK" != oui ]; then
    pct stop "$CTID" >/dev/null 2>&1 || true
    pct destroy "$CTID" >/dev/null 2>&1 || true
    die "conteneur $CTID supprimé ; relancez ce script avec d'autres réglages réseau."
  fi
fi

step "Fuseau horaire (celui du nœud)"
TZ_NODE=$(timedatectl show -p Timezone --value 2>/dev/null || true)
[ -n "$TZ_NODE" ] || TZ_NODE=$(cat /etc/timezone 2>/dev/null || true)
[ -n "$TZ_NODE" ] || TZ_NODE=Etc/UTC
if ctq test -e "/usr/share/zoneinfo/$TZ_NODE" && ctq ln -sf "/usr/share/zoneinfo/$TZ_NODE" /etc/localtime \
   && ctq bash -c "echo '$TZ_NODE' > /etc/timezone"; then
  echo "$TZ_NODE"
else
  echo "ATTENTION : fuseau horaire « $TZ_NODE » non réglé dans le conteneur (heures affichées en UTC). L'installation continue."
fi

step "Mises à jour de Debian dans le conteneur (quelques minutes)"
if ct bash -c "export DEBIAN_FRONTEND=noninteractive; apt-get update -q && apt-get -y -q full-upgrade && apt-get -y -q install unattended-upgrades && printf 'APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n' > /etc/apt/apt.conf.d/20auto-upgrades"; then
  echo "Mises à jour faites ; mises à jour de sécurité automatiques activées."
else
  echo "ATTENTION : mises à jour impossibles (pas d'accès à Internet ?). VM Factory fonctionne sans ;"
  echo "  faites-les plus tard : pct exec $CTID -- bash -c 'apt-get update && apt-get -y full-upgrade && apt-get -y install unattended-upgrades'"
fi

step "Installation de VM Factory $VERSION"
ct bash -c "id vmfactory >/dev/null 2>&1 || useradd --system --home-dir $DATA --shell /usr/sbin/nologin vmfactory"
ct install -d -m 0700 -o vmfactory -g vmfactory "$DATA"
push_files
write_unit "$IP,$HOST${NAME:+,$NAME}"
ct systemctl enable --now vmfactory
wait_service
if [ "$TS" = oui ]; then enable_tailscale; fi
show_access "$IP" "$NAME"
echo
echo "Ensuite : ouvrez l'adresse depuis votre PC, vérifiez l'empreinte, créez votre compte avec le code,"
echo "puis ajoutez vos serveurs Proxmox (« Ajouter un serveur »). Le conteneur doit pouvoir joindre leur port 8006."
exit 0
