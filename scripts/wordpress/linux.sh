#!/bin/bash
# WordPress (wp-cli) sous Apache à l'adresse /wordpress, base MariaDB « wordpress ». Relancé : WordPress mis à jour
# (cœur, extensions, thèmes), le contenu du site reste.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
umask 022
ADMIN="${VMF_P_ADMIN_USER:-labo}"
ADMINPASS="${VMF_P_ADMIN_PASSWORD:-P@ssw0rd}"
TITLE="${VMF_P_TITLE:-Site de TP}"
DIR=/var/www/wordpress
apt-get update
apt-get install -y apache2 libapache2-mod-php mariadb-server curl \
  php-cli php-mysql php-curl php-gd php-mbstring php-xml php-zip php-intl php-imagick
systemctl enable --now mariadb apache2

# Base de données : mot de passe propre à cette VM, gardé dans wp-config.php
if [ ! -f "$DIR/wp-config.php" ]; then
  DBPASS=$(head -c 64 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)
  mysql <<SQL
CREATE DATABASE IF NOT EXISTS wordpress CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS 'wordpress'@'localhost' IDENTIFIED BY '${DBPASS}';
ALTER USER 'wordpress'@'localhost' IDENTIFIED BY '${DBPASS}';
GRANT ALL PRIVILEGES ON wordpress.* TO 'wordpress'@'localhost';
FLUSH PRIVILEGES;
SQL
fi

# wp-cli : outil officiel en ligne de commande de WordPress
curl -fsSL --retry 3 -o /usr/local/bin/wp https://raw.githubusercontent.com/wp-cli/builds/gh-pages/phar/wp-cli.phar
chmod 755 /usr/local/bin/wp
mkdir -p "$DIR" /var/tmp/wp-cli
chown www-data:www-data "$DIR" /var/tmp/wp-cli
wp() { runuser -u www-data -- env HOME=/var/tmp/wp-cli WP_CLI_CACHE_DIR=/var/tmp/wp-cli /usr/local/bin/wp --path="$DIR" "$@"; }

if [ ! -f "$DIR/wp-config.php" ]; then
  [ -f "$DIR/wp-load.php" ] || wp core download --locale=fr_FR
  wp config create --dbname=wordpress --dbuser=wordpress --dbpass="$DBPASS" --dbhost=localhost --locale=fr_FR
  ip=$(hostname -I | awk '{print $1}')
  wp core install --url="http://$ip/wordpress" --title="$TITLE" --admin_user="$ADMIN" --admin_password="$ADMINPASS" \
    --admin_email="$ADMIN@labo.internal" --skip-email
  echo "WordPress installé (adresse enregistrée : http://$ip/wordpress)"
else
  echo "WordPress déjà installé : mise à jour"
  wp core update
  wp plugin update --all || true
  wp theme update --all || true
fi

cat > /etc/apache2/conf-available/wordpress.conf <<'CONF'
# Généré par VM Factory : WordPress à l'adresse /wordpress, quel que soit le site principal
Alias /wordpress /var/www/wordpress
<Directory /var/www/wordpress>
    Options FollowSymLinks
    AllowOverride All
    DirectoryIndex index.php
    Require all granted
</Directory>
CONF
a2enmod -q rewrite
a2enconf -q wordpress
systemctl reload apache2
code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1/wordpress/ || true)
case "$code" in 200|301|302) ;; *) echo "WordPress ne répond pas (code HTTP : ${code:-aucun})"; exit 1 ;; esac
echo "WordPress répond sur /wordpress/"
