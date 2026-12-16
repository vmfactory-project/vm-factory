#!/bin/bash
# Installe VM Factory dans un conteneur LXC Debian 13, sur CE nœud Proxmox VE (étape 2f).
#
# Ce script n'est pas lancé tel quel : tools/proxmox/paquet-conteneur.sh l'assemble avec le serveur compilé dans
# un seul fichier, paquets/vmfactory-conteneur-<version>.sh. Copiez ce fichier sur le nœud, puis, EN ROOT :
#
#   bash vmfactory-conteneur-<version>.sh                          installation (questions posées une à une)
#   bash vmfactory-conteneur-<version>.sh --mettre-a-jour <CTID>   mise à jour du conteneur <CTID> (données gardées)
#
# Ce que fait l'installation :
#   - télécharge le modèle Debian 13 de Proxmox s'il n'est pas déjà là ;
#   - crée un conteneur NON privilégié (1 cœur, 512 Mo, 4 Go), adresse FIXE, démarrage avec le nœud ;
#   - y applique les mises à jour de Debian et active les mises à jour de sécurité automatiques ;
#   - y installe le serveur VM Factory comme service (compte système « vmfactory », sans droits root),
#     joignable en HTTPS sur le port 8443, connexion obligatoire ;
#   - affiche l'adresse, l'empreinte du certificat et le CODE DE PREMIÈRE CONNEXION.
# Rien n'est modifié sur le nœud en dehors du nouveau conteneur et du modèle Debian téléchargé.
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
ask() { # ask VARIABLE "question" "valeur proposée"
  local answer
  if [ -n "${3:-}" ]; then read -r -p "$2 [$3] : " answer; else read -r -p "$2 : " answer; fi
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
ctq() { pct exec "$CTID" -- "$@"; }
ct() {
  local rc=0
  pct exec "$CTID" -- "$@" || rc=$?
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
  if ctq journalctl -u vmfactory -n 30 -o cat 2>/dev/null | grep -q -E "NAMESPACE|226"; then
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

show_access() { # adresse, empreinte, code
  local fp code
  fp=$(ctq journalctl -u vmfactory -o cat 2>/dev/null | sed -n 's/^Empreinte du certificat : //p' | tail -n 1)
  code=$(ctq cat "$DATA/code-premiere-connexion" 2>/dev/null || true)
  echo
  echo "================================================================================"
  echo " VM Factory $VERSION est prêt dans le conteneur $CTID."
  echo
  [ -n "${1:-}" ] && echo " Adresse : https://$1:$PORT/"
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

# --- Mise à jour d'un conteneur existant ---
if [ "${1:-}" = "--mettre-a-jour" ]; then
  CTID=${2:-}
  [[ $CTID =~ ^[0-9]+$ ]] || die "indiquez le numéro du conteneur : --mettre-a-jour 120"
  pct status "$CTID" >/dev/null 2>&1 || die "conteneur $CTID introuvable sur ce nœud."
  pct status "$CTID" | grep -q running || { step "Démarrage du conteneur $CTID"; pct start "$CTID"; sleep 3; }
  ctq test -x "$OPT/vmf-serveur" || die "le conteneur $CTID ne contient pas VM Factory ($OPT/vmf-serveur)."
  step "Mise à jour de VM Factory vers $VERSION (données gardées : comptes, serveurs, dispositions)"
  ct systemctl stop vmfactory
  push_files
  ct systemctl start vmfactory
  wait_service
  IP=$(ctq hostname -I 2>/dev/null | awk '{print $1}')
  show_access "$IP"
  exit 0
fi
[ -z "${1:-}" ] || die "option inconnue : $1 (seule option : --mettre-a-jour <CTID>)"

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
  printf '%s\n' "${STORES[@]}" | grep -qx -- "$STORE" && break
  echo "  Choisissez un des stockages listés."
done

mapfile -t BRIDGES < <(ls /sys/class/net | grep -E '^vmbr[0-9]+$' || true)
[ "${#BRIDGES[@]}" -gt 0 ] || die "aucun pont réseau (vmbr…) sur ce nœud."
echo "  Ponts réseau : ${BRIDGES[*]}  (vmbr0 = en général le réseau de la box ; un autre pont pour un réseau derrière un pfSense)"
while :; do
  ask BRIDGE "Pont réseau du conteneur" "${BRIDGES[0]}"
  printf '%s\n' "${BRIDGES[@]}" | grep -qx -- "$BRIDGE" && break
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
  NAME=$(pveam available --section system | awk '{print $2}' | grep -E '^debian-13-standard_.*_amd64\.tar\.(zst|gz|xz)$' | sort -V | tail -n 1 || true)
  [ -n "$NAME" ] || die "modèle Debian 13 introuvable dans la liste de Proxmox."
  echo "Téléchargement de $NAME dans $TSTORE…"
  pveam download "$TSTORE" "$NAME" || die "téléchargement du modèle impossible."
  TPL="$TSTORE:vztmpl/$NAME"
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
cat > "$TMP/vmfactory.service" <<EOF
[Unit]
Description=VM Factory (édition perso)
After=network-online.target
Wants=network-online.target

[Service]
User=vmfactory
Group=vmfactory
WorkingDirectory=$DATA
ExecStart=$OPT/vmf-serveur -donnees $DATA -ecoute :$PORT -projet $OPT/projet -noms $IP,$HOST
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
ct systemctl enable --now vmfactory
wait_service
show_access "$IP"
echo
echo "Ensuite : ouvrez l'adresse depuis votre PC, vérifiez l'empreinte, créez votre compte avec le code,"
echo "puis ajoutez vos serveurs Proxmox (« Ajouter un serveur »). Le conteneur doit pouvoir joindre leur port 8006."
exit 0
