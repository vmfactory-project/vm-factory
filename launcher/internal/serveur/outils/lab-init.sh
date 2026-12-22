#!/bin/bash
# lab-init : agent de première configuration d'une VM Linux.
#
# Le lanceur attache un CD virtuel nommé LABCFG contenant :
#   lab.env                  -> nom d'hôte, IP, mot de passe, liste de fonctionnalités…
#   feature-<id>.sh          -> scripts des fonctionnalités demandées (dhcp-server, dns-server…)
# Deux phases (deux unités systemd) :
#   early : avant le réseau   -> nom d'hôte, mot de passe, clés SSH, adresse IP
#   late  : après le réseau   -> installation des fonctionnalités (nécessite Internet via pfSense/NAT)
# Rien n'est refait aux démarrages suivants (marqueur = identifiant d'instance).
#
# Deux façons de régler le réseau, choisies automatiquement :
#   - images Debian fabriquées par le projet : ifupdown, carte eth0 (/etc/network/interfaces) ;
#   - autres Linux installés à la main (Linux Mint, AlmaLinux…, préparés par preparer.sh) : NetworkManager, première
#     carte Ethernet quel que soit son nom (enp0s3 sous VirtualBox, ens33 sous VMware…).
set -u
PHASE="${1:-early}"
# Variables LABINIT_* : uniquement pour les tests automatisés (valeurs normales par défaut)
STATE="${LABINIT_STATE:-/var/lib/lab-init}"
LOG="${LABINIT_LOG:-/var/log/lab-init.log}"
ETC="${LABINIT_ETC:-/etc}"
MNT="${LABINIT_MNT:-/mnt/labcfg}"
mkdir -p "$STATE"
log() { echo "$(date '+%F %T') [$PHASE] $*" | tee -a "$LOG" >&2; }

find_cd() {
  local dev
  local tries=45
  [ -f "$STATE/instance-id" ] && tries=5         # VM déjà configurée : inutile d'attendre longtemps un CD éjecté
  for _ in $(seq 1 "$tries"); do                 # le CD peut mettre quelques secondes à apparaître
    dev=$(blkid -L LABCFG 2>/dev/null) && [ -n "$dev" ] && { echo "$dev"; return 0; }
    sleep 1
  done
  return 1
}

# Disque agrandi par le lanceur : on étend la partition racine et son système de fichiers.
# Sans effet si le disque n'a pas grandi (growpart répond NOCHANGE). Fait à chaque démarrage.
grow_root() {
  command -v growpart >/dev/null 2>&1 || return 0
  local src disk part fs ok=1
  src=$(findmnt -no SOURCE / 2>/dev/null) || return 0          # ex. /dev/sda1
  case "$src" in /dev/sd?[0-9]*|/dev/vd?[0-9]*) ;; *) return 0 ;; esac
  disk=${src%%[0-9]*}; part=${src#"$disk"}
  if growpart "$disk" "$part" >>"$LOG" 2>&1; then
    fs=$(findmnt -no FSTYPE / 2>/dev/null)
    case "$fs" in
      ext*)  resize2fs "$src" >>"$LOG" 2>&1 || ok=0 ;;
      xfs)   xfs_growfs / >>"$LOG" 2>&1 || ok=0 ;;                 # AlmaLinux, Rocky, Fedora…
      btrfs) btrfs filesystem resize max / >>"$LOG" 2>&1 || ok=0 ;;
      *)     log "Système de fichiers $fs : agrandissement non géré"; ok=0 ;;
    esac
    [ "$ok" = 1 ] && log "Partition $src agrandie : $(df -h / | awk 'NR==2{print $2}')"
  fi
}

# Méthode réseau : ifupdown (images Debian du projet) ou NetworkManager (autres Linux).
use_nm() {
  [ -n "${LABINIT_NM:-}" ] && { [ "$LABINIT_NM" = 1 ]; return; }   # tests automatisés
  if command -v ifup >/dev/null 2>&1 && [ -e /sys/class/net/eth0 ]; then return 1; fi
  command -v nmcli >/dev/null 2>&1 || [ -x /usr/sbin/NetworkManager ]
}

# Première carte Ethernet physique (pas lo, ni ponts ou cartes virtuelles).
first_nic() {
  [ -n "${LABINIT_NIC:-}" ] && { echo "$LABINIT_NIC"; return; }
  local n
  for n in /sys/class/net/*; do
    n=${n##*/}
    [ "$n" = lo ] && continue
    [ -e "/sys/class/net/$n/device" ] || continue
    echo "$n"; return
  done
  echo eth0
}

# SELinux (AlmaLinux…) : un fichier écrit par l'agent doit avoir l'étiquette attendue par le service qui le lit.
relabel() { command -v restorecon >/dev/null 2>&1 && restorecon -F "$@" >/dev/null 2>&1; return 0; }

# Profil NetworkManager « lab » (fichier keyfile, écrit avant le démarrage de NetworkManager) : priorité sur tout
# autre profil (celui créé à l'installation, ou par netplan sous Ubuntu/Mint), nouvelles tentatives sans fin en DHCP.
write_nm() {
  local nic dir f
  nic=$(first_nic)
  dir="$ETC/NetworkManager/system-connections"; f="$dir/lab.nmconnection"
  mkdir -p "$dir"
  {
    printf '[connection]\nid=lab\ntype=ethernet\ninterface-name=%s\nautoconnect=true\nautoconnect-priority=100\nautoconnect-retries=0\n\n[ethernet]\n\n' "$nic"
    if [ "$LAB_NET_MODE" = "static" ]; then
      printf '[ipv4]\nmethod=manual\naddress1=%s/%s,%s\n' "$LAB_IP" "$LAB_PREFIX" "$LAB_GATEWAY"
      [ -n "${LAB_DNS:-}" ] && printf 'dns=%s;\n' "$(echo $LAB_DNS | tr ' ' ';')"
      printf 'dns-search=%s;\n' "${LAB_DOMAIN:-labo.internal}"
    else
      printf '[ipv4]\nmethod=auto\n'
    fi
    printf '\n[ipv6]\nmethod=disabled\n'
  } > "$f"
  chmod 600 "$f"
  relabel "$f"
  log "Réseau (NetworkManager, carte $nic) : ${LAB_NET_MODE:-dhcp}${LAB_IP:+ $LAB_IP/$LAB_PREFIX via $LAB_GATEWAY}"
}

# Réglages trouvés dans un dossier (CD monté, ou fichiers déposés par l'agent invité) : appliqués une seule fois.
use_config() {
  local src="$1" new_id old_id
  # shellcheck disable=SC1091
  new_id=$(. "$src/lab.env" && echo "$LAB_INSTANCE_ID")
  old_id=$(cat "$STATE/instance-id" 2>/dev/null || true)
  if [ "$new_id" != "$old_id" ]; then
    log "Nouvelle instance ($new_id) : configuration initiale"
    rm -rf "$STATE/current"; mkdir -p "$STATE/current"; chmod 700 "$STATE/current"
    cp "$src"/lab.env "$src"/feature-*.sh "$STATE/current/" 2>/dev/null || true
    echo "$new_id" > "$STATE/instance-id"
    rm -f "$STATE"/done-*
    apply_base
  fi
}

early() {
  grow_root
  ssh-keygen -A >/dev/null 2>&1          # clés SSH propres à cette VM (supprimées à la fabrication du template)
  # Sur un Proxmox où le jeton ne peut pas envoyer de CD, VM Factory dépose les réglages par l'agent invité :
  # $STATE/incoming.<fichier> (lab.env écrit en dernier), puis redémarre la VM. Ils contiennent le mot de passe du
  # compte : déplacés dans un dossier réservé à root, appliqués, puis effacés.
  if [ -f "$STATE/incoming.lab.env" ]; then
    local inc="$STATE/incoming" f
    rm -rf "$inc"; mkdir -p "$inc"; chmod 700 "$inc"
    for f in "$STATE"/incoming.*; do mv "$f" "$inc/${f##*/incoming.}"; done
    log "Réglages déposés par l'agent invité"
    use_config "$inc"
    rm -rf "$inc"
  elif dev=$(find_cd); then
    mkdir -p $MNT
    if mount -o ro "$dev" $MNT 2>>"$LOG"; then
      use_config "$MNT"
      umount $MNT
    fi
  else
    log "Aucun CD LABCFG : démarrage normal"
  fi
}

# Bureau (GNOME, Cinnamon, Xfce, KDE…) : réglages qui citent le compte par son nom. Ouverture de session automatique
# (LightDM, GDM, SDDM), compte présélectionné à l'écran de connexion, session et image du compte, favoris du
# gestionnaire de fichiers. Sans effet sur une VM sans bureau.
rename_desktop() {
  local old="$1" new="$2" f as="${LABINIT_ACCOUNTS:-/var/lib/AccountsService}"
  for f in "$ETC"/lightdm/lightdm.conf "$ETC"/lightdm/lightdm.conf.d/*.conf "$ETC"/gdm3/daemon.conf "$ETC"/gdm3/custom.conf \
           "$ETC"/gdm/custom.conf "$ETC"/sddm.conf "$ETC"/sddm.conf.d/*.conf; do
    [ -f "$f" ] && sed -i -E "s/^([[:space:]]*(autologin-user|AutomaticLogin|TimedLogin|User)[[:space:]]*=[[:space:]]*)$old[[:space:]]*\$/\1$new/" "$f"
  done
  for f in "${LABINIT_LIGHTDM:-/var/lib/lightdm}"/.cache/*/state; do
    [ -f "$f" ] && sed -i "s/^last-user=$old\$/last-user=$new/" "$f"
  done
  if [ -f "$as/users/$old" ]; then
    mv "$as/users/$old" "$as/users/$new"
    sed -i "s|/home/$old/|/home/$new/|g; s|icons/$old\$|icons/$new|" "$as/users/$new"
  fi
  [ -f "$as/icons/$old" ] && mv "$as/icons/$old" "$as/icons/$new"
  f="${LABINIT_HOME:-/home}/$new/.config/gtk-3.0/bookmarks"
  [ -f "$f" ] && sed -i "s|file:///home/$old/|file:///home/$new/|g" "$f"
  return 0
}

# Renomme le compte du modèle (LAB_USER, ex. user) en LAB_LOGIN_USER (ex. alex) : même UID, même
# dossier personnel (déplacé), mêmes droits sudo, ouverture de session automatique conservée (version graphique).
rename_user() {
  local old="${LAB_USER:-}" new="${LAB_LOGIN_USER:-}"
  [ -n "$new" ] && [ -n "$old" ] || return 0
  id "$new" >/dev/null 2>&1 && return 0                                   # déjà fait (ou même nom)
  if ! id "$old" >/dev/null 2>&1; then
    # Compte annoncé absent (modèle préparé avec un autre nom) : le seul compte de connexion ordinaire de la VM
    local only
    only=$(awk -F: '$3 >= 1000 && $3 < 60000 && $7 !~ /(nologin|false)$/ {print $1}' $ETC/passwd)
    if [ -n "$only" ] && [ "$(printf '%s\n' "$only" | wc -l)" = 1 ]; then
      log "Compte $old absent : le compte du modèle est $only"
      old=$only
    else
      log "Compte $old absent : renommage en $new impossible"; return 0
    fi
  fi
  [ "$new" != "$old" ] || return 0
  if usermod -l "$new" -d "/home/$new" -m -c "$new" "$old" >>"$LOG" 2>&1; then
    getent group "$old" >/dev/null && groupmod -n "$new" "$old" >>"$LOG" 2>&1
    [ -f "$ETC/sudoers.d/90-lab" ] && sed -i "s/^$old /$new /" "$ETC/sudoers.d/90-lab"
    [ -f "$ETC/lightdm/lightdm.conf.d/50-lab-autologin.conf" ] &&
      sed -i "s/^autologin-user=$old\$/autologin-user=$new/" "$ETC/lightdm/lightdm.conf.d/50-lab-autologin.conf"
    rename_desktop "$old" "$new"
    log "Compte $old renommé en $new"
  else
    log "Renommage de $old en $new impossible (détails ci-dessus)"
  fi
}

apply_base() {
  # shellcheck disable=SC1091
  . "$STATE/current/lab.env"
  # Nom d'hôte
  echo "$LAB_HOSTNAME" > $ETC/hostname
  hostname "$LAB_HOSTNAME"
  sed -i '/^127\.0\.1\.1/d' $ETC/hosts
  echo "127.0.1.1 $LAB_HOSTNAME.${LAB_F_AD_JOIN_DOMAIN:-${LAB_DOMAIN:-labo.internal}} $LAB_HOSTNAME" >> $ETC/hosts   # hostname -f : nom complet
  relabel $ETC/hostname $ETC/hosts
  # Compte de connexion choisi dans le lanceur (le compte du template est renommé), puis son mot de passe
  rename_user
  local who="${LAB_LOGIN_USER:-$LAB_USER}"
  if [ -n "${LAB_ADMIN_PASSWORD:-}" ] && id "$who" >/dev/null 2>&1; then
    echo "$who:$LAB_ADMIN_PASSWORD" | chpasswd && log "Compte de connexion : $who"
    # Trousseau du bureau : chiffré avec le mot de passe du modèle, il ne s'ouvrirait plus ; recréé à la 1re session
    rm -rf "/home/$who/.local/share/keyrings"
  fi
  # Réseau : NetworkManager (Linux installés à la main) ou ifupdown (images Debian : eth0, net.ifnames=0)
  if use_nm; then
    write_nm
  elif [ "$LAB_NET_MODE" = "static" ]; then
    log "IP statique $LAB_IP/$LAB_PREFIX via $LAB_GATEWAY"
    mkdir -p "$ETC/network"
    cat > $ETC/network/interfaces <<NET
auto lo
iface lo inet loopback

auto eth0
iface eth0 inet static
    address $LAB_IP/$LAB_PREFIX
    gateway $LAB_GATEWAY
NET
    : > $ETC/resolv.conf
    for d in $LAB_DNS; do echo "nameserver $d" >> $ETC/resolv.conf; done
    echo "search ${LAB_DOMAIN:-labo.internal}" >> $ETC/resolv.conf
  else
    log "IP automatique (DHCP)"
    mkdir -p "$ETC/network"
    printf 'auto lo\niface lo inet loopback\n\nauto eth0\niface eth0 inet dhcp\n' > $ETC/network/interfaces
  fi
}

late() {
  [ -f "$STATE/current/lab.env" ] || { log "rien à faire"; exit 0; }
  # shellcheck disable=SC1091
  set -a; . "$STATE/current/lab.env"; set +a      # set -a : les variables LAB_* sont transmises aux scripts de fonctionnalités
  # VM en DHCP : le serveur DHCP du réseau (une autre VM du labo) peut démarrer après nous.
  # ifupdown abandonne après une minute ; on réessaie donc nous-mêmes (10 minutes au plus).
  if [ "${LAB_NET_MODE:-}" = "dhcp" ] && use_nm; then
    nic=$(first_nic)
    for i in $(seq 1 24); do   # NetworkManager réessaie seul (autoconnect-retries=0) ; on attend 10 minutes au plus
      ip -4 -o addr show dev "$nic" scope global 2>/dev/null | grep -q inet && break
      [ "$i" = 1 ] && log "En attente d'une adresse DHCP…"
      sleep 25
    done
    ip -4 -o addr show dev "$nic" scope global 2>/dev/null | grep -q inet && log "Adresse DHCP obtenue" || log "Aucune adresse DHCP obtenue (aucun serveur DHCP sur ce réseau ?)"
  elif [ "${LAB_NET_MODE:-}" = "dhcp" ]; then
    for i in $(seq 1 24); do
      ip -4 -o addr show dev eth0 scope global 2>/dev/null | grep -q inet && break
      [ "$i" = 1 ] && log "En attente d'une adresse DHCP…"
      timeout 20 dhclient -1 -q eth0 >>"$LOG" 2>&1 || true
      sleep 5
    done
    ip -4 -o addr show dev eth0 scope global 2>/dev/null | grep -q inet && log "Adresse DHCP obtenue" || log "Aucune adresse DHCP obtenue (aucun serveur DHCP sur ce réseau ?)"
  fi
  [ -n "${LAB_FEATURES// /}" ] || { log "aucune fonctionnalité demandée"; exit 0; }
  # Attendre Internet (utile pour apt) – 90 s maximum
  for _ in $(seq 1 45); do getent hosts deb.debian.org >/dev/null 2>&1 && break; sleep 2; done
  POLICY="${LABINIT_POLICY:-/usr/sbin/policy-rc.d}"
  if command -v apt-get >/dev/null 2>&1; then   # famille Debian (Debian, Ubuntu, Linux Mint…)
    # Les listes de paquets sont vidées à la fabrication du template : il faut les récupérer avant tout « apt install »
    for _ in 1 2 3; do apt-get update >>"$LOG" 2>&1 && break; sleep 5; done
    # Pendant les installations, interdire le démarrage automatique des services : sinon dpkg les lance avec leur
    # configuration par défaut (message « FAILED » pour isc-dhcp-server) ; chaque fonctionnalité les démarre elle-même.
    printf '#!/bin/sh\nexit 101\n' > "$POLICY"; chmod 755 "$POLICY"
  fi
  for f in $LAB_FEATURES; do
    [ -f "$STATE/done-$f" ] && continue
    script="$STATE/current/feature-$f.sh"
    [ -f "$script" ] || { log "script manquant pour $f"; continue; }
    log "Fonctionnalité : $f"
    if ( set -e; set -a; . "$STATE/current/lab.env"; set +a; export DEBIAN_FRONTEND=noninteractive; bash "$script" ) >>"$LOG" 2>&1; then
      touch "$STATE/done-$f"; log "  $f : OK"
    else
      log "  $f : ÉCHEC (détails dans $LOG)"
    fi
  done
  rm -f "$POLICY"
}

case "$PHASE" in early) early ;; late) late ;; *) echo "usage: $0 early|late" >&2; exit 2 ;; esac
