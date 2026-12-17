#!/bin/bash
# MariaDB + phpMyAdmin (archive officielle) sous Apache, à l'adresse /phpmyadmin (le site principal n'est pas touché :
# compatible avec GLPI, WordPress…). Configuration dans /etc/phpmyadmin. Relancé : phpMyAdmin mis à jour.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
umask 022
DBUSER="${VMF_P_DB_USER:-labo}"
DBPASS="${VMF_P_DB_PASSWORD:-P@ssw0rd}"
[[ "$DBUSER" =~ ^[A-Za-z0-9_-]{1,32}$ ]] || { echo "Nom de compte MariaDB invalide"; exit 1; }
apt-get update
apt-get install -y apache2 libapache2-mod-php mariadb-server curl \
  php-cli php-mysql php-mbstring php-xml php-zip php-gd php-curl php-bz2 php-intl
systemctl enable --now mariadb apache2
SQLPASS=$(printf '%s' "$DBPASS" | sed "s/'/''/g")
mysql <<SQL
CREATE USER IF NOT EXISTS '${DBUSER}'@'localhost' IDENTIFIED BY '${SQLPASS}';
ALTER USER '${DBUSER}'@'localhost' IDENTIFIED BY '${SQLPASS}';
GRANT ALL PRIVILEGES ON *.* TO '${DBUSER}'@'localhost' WITH GRANT OPTION;
FLUSH PRIVILEGES;
SQL

VER=$(curl -fsSL https://www.phpmyadmin.net/home_page/version.txt | head -1 | tr -d '[:space:]')
[ -n "$VER" ] || { echo "Impossible de connaître la dernière version de phpMyAdmin (accès Internet ?)"; exit 1; }
echo "phpMyAdmin $VER"
if [ "$(cat /etc/phpmyadmin/.vmf-version 2>/dev/null || true)" != "$VER" ] || [ ! -f /usr/share/phpmyadmin/index.php ]; then
  tmp=$(mktemp -d -p /var/tmp phpmyadmin.XXXXXX)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL --retry 3 -o "$tmp/pma.tgz" "https://files.phpmyadmin.net/phpMyAdmin/$VER/phpMyAdmin-$VER-all-languages.tar.gz"
  tar -xzf "$tmp/pma.tgz" -C "$tmp" --no-same-owner
  rm -rf /usr/share/phpmyadmin
  mv "$tmp/phpMyAdmin-$VER-all-languages" /usr/share/phpmyadmin
fi
mkdir -p /etc/phpmyadmin /var/lib/phpmyadmin/tmp
if [ ! -f /etc/phpmyadmin/config.inc.php ]; then
  secret=$(head -c 64 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 32)
  cat > /etc/phpmyadmin/config.inc.php <<PHP
<?php
// Généré par VM Factory (script « MariaDB + phpMyAdmin »)
\$cfg['blowfish_secret'] = '$secret';
\$i = 1;
\$cfg['Servers'][\$i]['auth_type'] = 'cookie';
\$cfg['Servers'][\$i]['host'] = 'localhost';
\$cfg['TempDir'] = '/var/lib/phpmyadmin/tmp';
PHP
fi
ln -sf /etc/phpmyadmin/config.inc.php /usr/share/phpmyadmin/config.inc.php
chown -R root:root /usr/share/phpmyadmin
chown root:www-data /etc/phpmyadmin/config.inc.php; chmod 640 /etc/phpmyadmin/config.inc.php
chown -R www-data:www-data /var/lib/phpmyadmin
echo "$VER" > /etc/phpmyadmin/.vmf-version
cat > /etc/apache2/conf-available/phpmyadmin.conf <<'CONF'
# Généré par VM Factory : phpMyAdmin à l'adresse /phpmyadmin, quel que soit le site principal
Alias /phpmyadmin /usr/share/phpmyadmin
<Directory /usr/share/phpmyadmin>
    Options SymLinksIfOwnerMatch
    DirectoryIndex index.php
    Require all granted
</Directory>
<Directory /usr/share/phpmyadmin/setup>
    Require all denied
</Directory>
CONF
a2enconf -q phpmyadmin
systemctl reload apache2
code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1/phpmyadmin/ || true)
[ "$code" = 200 ] || { echo "phpMyAdmin ne répond pas (code HTTP : ${code:-aucun})"; exit 1; }
echo "phpMyAdmin $VER répond sur /phpmyadmin/"
