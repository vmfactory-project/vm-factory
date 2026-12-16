#!/bin/bash
# Prépare un Proxmox VE pour VM Factory : pool, rôles, compte, droits et UN jeton d'API, au niveau choisi.
# À lancer EN ROOT dans le Shell du nœud (interface web > nœud > Shell). C'est la méthode MANUELLE : la page
# « Ajouter un serveur » sait faire la même chose toute seule avec le mot de passe root (méthode par défaut).
#
# Niveaux (--niveau=…), chacun comprend les précédents :
#   audit      lecture seule de tout le serveur : tableau de bord et audit
#   vmfactory  + créer, gérer, sauvegarder et mettre à jour les VM de VM Factory (pool « vmfactory » seulement) ;
#              la mise à jour lance des commandes dans ces VM : c'est être root DANS ces VM          (par défaut)
#   toutes     + les mêmes droits sur TOUTES les VM et tous les stockages du serveur
#   root       + droits complets sur tout Proxmox (rôle Administrator)
#
# Sans --appliquer, le script AFFICHE seulement ce qu'il ferait. Relancé avec un autre niveau, il REMPLACE les droits
# du compte (le jeton reste le même : rien à changer dans la page). On peut le relancer sans risque.
#
#   ./preparer-vmfactory.sh --niveau=audit                          simulation
#   ./preparer-vmfactory.sh --niveau=vmfactory --appliquer          préparation (puis recopier jeton et secret)
#   ./preparer-vmfactory.sh --niveau=root --appliquer               changer de niveau plus tard
#   options : --stockage-vm=nom --stockage-iso=nom --pool=nom --nouveau-jeton (recrée le jeton : nouveau secret)
#
# Compte : vmfactory@pve sur un Proxmox seul. Dans un CLUSTER, les comptes et leurs droits sont communs à tous les
# nœuds : chaque nœud reçoit donc SON compte, vmfactory-<nœud>@pve (nœud où le script est lancé), avec ses propres
# droits et son jeton. Lancez le script sur chaque nœud à déclarer dans la page, avec le niveau voulu pour ce nœud.
#
# Tout retirer ensuite (sur le nœud) : pveum user delete <compte> ; pveum role delete VMFactory ;
# pveum role delete VMFactoryISO ; pveum pool delete vmfactory (une fois le pool vide).
# Réalisé par Julien CHATILLON et François FERMENT.
set -euo pipefail

POOL=vmfactory
USER_ID=vmfactory@pve
NODE=$(hostname -s 2>/dev/null || hostname)
if [ -f /etc/pve/corosync.conf ]; then   # cluster : un compte par nœud (même règle que AccountFor dans droits.go)
  USER_ID="vmfactory-$(printf '%s' "$NODE" | tr 'A-Z' 'a-z' | sed 's/[^a-z0-9_.-]/-/g')@pve"
fi
TOKEN=serveur
LEVEL=vmfactory
VM_STORE=""   # vide : détecté (local-lvm, sinon le seul stockage lvmthin ou zfspool)
ISO_STORE=local
APPLY=0
NEWTOKEN=0
for a in "$@"; do
  case "$a" in
    --appliquer) APPLY=1 ;;
    --niveau=*) LEVEL=${a#*=} ;;
    --nouveau-jeton) NEWTOKEN=1 ;;
    --stockage-vm=*) VM_STORE=${a#*=} ;;
    --stockage-iso=*) ISO_STORE=${a#*=} ;;
    --pool=*) POOL=${a#*=} ;;
    -h|--help) sed -n '2,26p' "$0"; exit 0 ;;
    *) echo "Option inconnue : $a (aide : $0 --help)"; exit 2 ;;
  esac
done
case "$LEVEL" in
  audit) N=0 ;; vmfactory) N=1 ;; toutes) N=2 ;; root) N=3 ;;
  *) echo "ÉCHEC : niveau inconnu « $LEVEL » (audit, vmfactory, toutes ou root)."; exit 2 ;;
esac

# Droits du rôle VMFactory : MÊME LISTE que VMPrivs dans launcher/internal/pve/droits.go (vérifié par les tests).
PRIVS="VM.Allocate VM.Clone VM.Audit VM.PowerMgmt VM.Console VM.Config.CDROM VM.Config.CPU VM.Config.Memory VM.Config.Disk VM.Config.Network VM.Config.Options VM.Config.HWType VM.GuestAgent.Audit VM.GuestAgent.FileRead VM.GuestAgent.Unrestricted VM.Snapshot VM.Backup Datastore.Audit Datastore.AllocateSpace Datastore.AllocateTemplate SDN.Use Sys.Audit Pool.Audit Pool.Allocate"

command -v pveum >/dev/null || { echo "ÉCHEC : pveum introuvable. Lancez ce script dans le Shell d'un nœud Proxmox VE."; exit 1; }
[ "$(id -u)" = 0 ] || { echo "ÉCHEC : lancez ce script en root."; exit 1; }
# Stockage des disques non indiqué : local-lvm s'il existe, sinon le seul stockage qui permet les clones liés
if [ "$N" -ge 1 ] && [ -z "$VM_STORE" ]; then
  if pvesm status | awk 'NR>1 {print $1}' | grep -qx local-lvm; then
    VM_STORE=local-lvm
  else
    THIN=$(pvesm status | awk 'NR>1 && ($2=="lvmthin" || $2=="zfspool") {print $1}')
    if [ "$(printf '%s\n' "$THIN" | grep -c .)" = 1 ]; then
      VM_STORE=$THIN
      echo "Stockage des disques détecté : $VM_STORE (pour en choisir un autre : --stockage-vm=nom)"
    else
      echo "ÉCHEC : impossible de choisir le stockage des disques tout seul. Stockages présents :"; pvesm status
      echo "Indiquez-le avec --stockage-vm=nom (de préférence un stockage lvmthin ou zfspool : clones liés)"; exit 1
    fi
  fi
fi
[ "$N" -ge 1 ] && for s in "$VM_STORE" "$ISO_STORE"; do
  pvesm status | awk 'NR>1 {print $1}' | grep -qx "$s" ||
    { echo "ÉCHEC : stockage « $s » introuvable. Stockages présents :"; pvesm status; echo "Choisissez avec --stockage-vm= et --stockage-iso="; exit 1; }
done

run() { # affiche la commande, puis l'exécute seulement avec --appliquer
  echo "  $*"
  if [ "$APPLY" = 1 ]; then "$@"; fi
}
exists() { pvesh get "$1" >/dev/null 2>&1; }

fingerprint() {
  local cert=/etc/pve/local/pveproxy-ssl.pem          # certificat personnalisé, s'il y en a un
  [ -f "$cert" ] || cert=/etc/pve/local/pve-ssl.pem
  openssl x509 -in "$cert" -noout -fingerprint -sha256 | cut -d= -f2
}

# Plan des droits : MÊME PLAN que ACLPlan dans launcher/internal/pve/droits.go (vérifié par les tests).
plan() {
  echo "/ PVEAuditor"
  if [ "$N" -ge 1 ]; then
    echo "/pool/$POOL VMFactory"; echo "/storage/$VM_STORE VMFactory"; echo "/storage/$ISO_STORE VMFactory"
    echo "/storage/$ISO_STORE VMFactoryISO"; echo "/sdn/zones/localnetwork VMFactory"
  fi
  if [ "$N" -ge 2 ]; then echo "/vms VMFactory"; echo "/storage VMFactory"; echo "/sdn/zones VMFactory"; fi
  if [ "$N" -ge 3 ]; then echo "/ Administrator"; fi
}

[ "$APPLY" = 1 ] && echo "== Préparation de ce Proxmox pour VM Factory, niveau « $LEVEL »" ||
  echo "== SIMULATION, niveau « $LEVEL » (rien n'est modifié ; relancez avec --appliquer)"

echo "-- Pool « $POOL » (contiendra les modèles et les VM de VM Factory)"
exists "/pools/$POOL" && echo "  (existe déjà)" || run pveum pool add "$POOL" --comment "VM de VM Factory"

echo "-- Rôles"
if exists /access/roles/VMFactory; then run pveum role modify VMFactory --privs "$PRIVS"; else run pveum role add VMFactory --privs "$PRIVS"; fi
# Supprimer un CD de configuration exige Datastore.Allocate : rôle à part, donné sur le seul stockage des ISO
exists /access/roles/VMFactoryISO && echo "  (VMFactoryISO existe déjà)" || run pveum role add VMFactoryISO --privs "Datastore.Allocate"

echo "-- Compte $USER_ID"
[ "$USER_ID" = vmfactory@pve ] || echo "  (cluster : compte propre au nœud $NODE ; les droits des autres nœuds ne sont pas touchés)"
exists "/access/users/$USER_ID" && echo "  (existe déjà)" || run pveum user add "$USER_ID" --comment "VM Factory"

echo "-- Droits du niveau « $LEVEL » (ceux d'un autre niveau sont retirés)"
WANT=$(plan)
CURRENT=$(pvesh get /access/acl --output-format json 2>/dev/null | perl -MJSON::PP -e '
  my $a = eval { decode_json(join("", <STDIN>)) } || [];
  for (@$a) { print "$_->{path} $_->{roleid}\n" if $_->{type} eq "user" && $_->{ugid} eq $ARGV[0] }' "$USER_ID")
while read -r path role; do
  [ -n "$path" ] || continue
  printf '%s\n' "$WANT" | grep -qxF "$path $role" || run pveum acl delete "$path" --users "$USER_ID" --roles "$role"
done <<< "$CURRENT"
while read -r path role; do
  run pveum acl modify "$path" --users "$USER_ID" --roles "$role"
done <<< "$WANT"

echo "-- Jeton « $TOKEN » (un seul, ses droits sont ceux du compte)"
SECRET=""
if exists "/access/users/$USER_ID/token/$TOKEN"; then
  if [ "$NEWTOKEN" = 1 ]; then
    run pveum user token remove "$USER_ID" "$TOKEN"
  else
    echo "  (existe déjà : inchangé. Son secret n'est affiché qu'à sa création ; pour un nouveau : --nouveau-jeton)"
  fi
fi
if [ "$NEWTOKEN" = 1 ] || ! exists "/access/users/$USER_ID/token/$TOKEN"; then
  echo "  pvesh create /access/users/$USER_ID/token/$TOKEN --privsep 0"
  if [ "$APPLY" = 1 ]; then
    SECRET=$(pvesh create "/access/users/$USER_ID/token/$TOKEN" --privsep 0 --output-format json |
      grep -o '"value" *: *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/')
  fi
fi

[ "$APPLY" = 1 ] || { echo; echo "Simulation terminée. Pour appliquer : bash $0 $* --appliquer"; exit 0; }

if [ -z "$SECRET" ]; then
  echo; echo "Droits du niveau « $LEVEL » appliqués. Le jeton n'a pas changé : rien à modifier dans la page (rechargez-la)."
  exit 0
fi
FP=$(fingerprint)
IP=$(hostname -I | awk '{print $1}')

cat <<FIN

================ À recopier dans la page « Ajouter un serveur » (mode manuel) ================
Nom affiché            : $(hostname)
Adresse                : https://$IP:8006   (ou l'adresse Tailscale de ce Proxmox)
Identifiant du jeton   : $USER_ID!$TOKEN
Secret du jeton        : $SECRET
Empreinte à comparer   : $FP
Niveau de droits       : $LEVEL
=============================================================================================
Le secret n'est affiché qu'UNE fois : recopiez-le maintenant, et ne le partagez pas.
FIN
