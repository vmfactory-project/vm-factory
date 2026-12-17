#!/bin/bash
# Zabbix : dépôt officiel repo.zabbix.com (Debian 13), serveur + interface web Apache (/zabbix) + base MariaDB + agent 2.
# Interface configurée directement (zabbix.conf.php) : pas d'assistant. Relancé : paquets mis à jour, base conservée.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
umask 022
ZV="${VMF_P_ZABBIX_VERSION:-8.0}"
DBPASS="${VMF_P_DB_PASSWORD:-P@ssw0rd}"
ADMIN="${VMF_P_ADMIN_USER:-labo}"
ADMINPASS="${VMF_P_ADMIN_PASSWORD:-P@ssw0rd}"
[[ "$ADMIN" =~ ^[A-Za-z0-9._-]{1,64}$ ]] || { echo "Compte administrateur invalide : lettres, chiffres, . _ - seulement"; exit 1; }
[[ "$ZV" =~ ^[0-9]+\.[0-9]+$ ]] || { echo "Version de Zabbix invalide (ex. 8.0, 7.0)"; exit 1; }
apt-get update
apt-get install -y curl apache2 mariadb-server
systemctl enable --now mariadb apache2

# Dépôt officiel de Zabbix
tmp=$(mktemp -d -p /var/tmp zabbix.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
url="https://repo.zabbix.com/zabbix/$ZV/release/debian/pool/main/z/zabbix-release/zabbix-release_latest_${ZV}+debian13_all.deb"
curl -fsSL --retry 3 -o "$tmp/zabbix-release.deb" "$url" || { echo "Dépôt Zabbix $ZV introuvable pour Debian 13 ($url)"; exit 1; }
dpkg -i "$tmp/zabbix-release.deb"
apt-get update
apt-get install -y zabbix-server-mysql zabbix-frontend-php zabbix-apache-conf zabbix-sql-scripts zabbix-agent2

# Base de données (schéma importé une seule fois)
SQLPASS=$(printf '%s' "$DBPASS" | sed "s/'/''/g")
mysql <<SQL
CREATE DATABASE IF NOT EXISTS zabbix CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
CREATE USER IF NOT EXISTS 'zabbix'@'localhost' IDENTIFIED BY '${SQLPASS}';
ALTER USER 'zabbix'@'localhost' IDENTIFIED BY '${SQLPASS}';
GRANT ALL PRIVILEGES ON zabbix.* TO 'zabbix'@'localhost';
FLUSH PRIVILEGES;
SQL
tables=$(mysql -N -e "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='zabbix'")
if [ "$tables" = 0 ]; then
  echo "Import du schéma de la base Zabbix (quelques minutes)…"
  # (pas de « ls a b | head » : avec pipefail, le fichier absent arrêtait le script sans message, code 2)
  schema=""
  for f in /usr/share/zabbix/sql-scripts/mysql/server.sql.gz /usr/share/zabbix-sql-scripts/mysql/server.sql.gz; do
    [ -f "$f" ] && { schema=$f; break; }
  done
  [ -n "$schema" ] || { echo "Schéma de base Zabbix introuvable (paquet zabbix-sql-scripts)"; exit 1; }
  mysql -e "SET GLOBAL log_bin_trust_function_creators = 1;"
  zcat "$schema" | mysql --default-character-set=utf8mb4 zabbix
  mysql -e "SET GLOBAL log_bin_trust_function_creators = 0;"
  # Compte unique du labo : le super-administrateur « Admin » (mot de passe zabbix) devient labo / P@ssw0rd (ou le compte
  # demandé), seulement à la première installation. Hachage bcrypt, comme celui de l'interface de Zabbix.
  HASH=$(ZP="$ADMINPASS" php -r 'echo password_hash(getenv("ZP"), PASSWORD_BCRYPT);')
  mysql zabbix <<SQL
UPDATE users SET username='${ADMIN}', passwd='${HASH}', attempt_failed=0 WHERE username='Admin';
SQL
  # Interface en français par défaut (chaque utilisateur peut changer la sienne)
  mysql zabbix -e "UPDATE settings SET value_str='fr_FR' WHERE name='default_lang'" 2>/dev/null || true
  echo "Compte administrateur de Zabbix : $ADMIN"
fi

# Serveur : mot de passe de la base
conf=/etc/zabbix/zabbix_server.conf
sed -i '/^DBPassword=/d' "$conf"
printf '\nDBPassword=%s\n' "$DBPASS" >> "$conf"

# Langues de l'interface : PHP a besoin des « locales » du système (sinon « Locale for language "en_US" is not found »
# sur chaque page). Les images Debian n'ont que fr_FR.UTF-8 : on ajoute en_US.UTF-8.
apt-get install -y locales
for l in en_US.UTF-8 fr_FR.UTF-8; do
  grep -q "^$l UTF-8" /etc/locale.gen || sed -i "s/^# *$l UTF-8/$l UTF-8/" /etc/locale.gen
  grep -q "^$l UTF-8" /etc/locale.gen || echo "$l UTF-8" >> /etc/locale.gen
done
locale-gen

# Interface web : configuration écrite directement (pas d'assistant)
ex=$(find /usr/share/zabbix -name zabbix.conf.php.example -print -quit 2>/dev/null || true)
[ -n "$ex" ] || { echo "Modèle zabbix.conf.php.example introuvable"; exit 1; }
mkdir -p /etc/zabbix/web
# Mot de passe écrit tel quel dans une chaîne PHP entre apostrophes (\ et ' échappés), sans passer par sed
PHPPASS=$(printf '%s' "$DBPASS" | sed -e 's/\\/\\\\/g' -e "s/'/\\\\'/g")
export PHPPASS SRVNAME="$(hostname)"
awk '
/^\$DB\[.PASSWORD.\]/ { printf "$DB[%cPASSWORD%c] = %c%s%c;\n", 39, 39, 39, ENVIRON["PHPPASS"], 39; next }
/^\$ZBX_SERVER_NAME/ { printf "$ZBX_SERVER_NAME = %c%s%c;\n", 39, ENVIRON["SRVNAME"], 39; next }
{ print }' "$ex" > /etc/zabbix/web/zabbix.conf.php
chown www-data:www-data /etc/zabbix/web/zabbix.conf.php
chmod 640 /etc/zabbix/web/zabbix.conf.php

systemctl enable zabbix-server zabbix-agent2 apache2
systemctl restart zabbix-server zabbix-agent2 apache2
sleep 3
systemctl is-active --quiet zabbix-server || { echo "Le serveur Zabbix ne démarre pas : journalctl -u zabbix-server"; exit 1; }
code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1/zabbix/ || true)
case "$code" in 200|302) ;; *) echo "L'interface Zabbix ne répond pas (code HTTP : ${code:-aucun})"; exit 1 ;; esac
echo "Zabbix $ZV : serveur actif, interface sur /zabbix/"
