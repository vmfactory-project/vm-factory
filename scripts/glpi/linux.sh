#!/bin/bash
# GLPI : PHP + MariaDB + archive officielle, installation complète en ligne de commande, avec le serveur web déjà
# présent dans la VM (Nginx ou Apache) ou, à défaut, Apache.
# Relancé (mise à jour du script, nouvel essai) : GLPI déjà installé est mis à jour, sans perte de données.
# Dossiers séparés du code (recommandation GLPI) : configuration /etc/glpi, données /var/lib/glpi, journaux /var/log/glpi.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
# Fichiers lisibles par le serveur web (www-data) : la session ouverte par les outils invités peut avoir un umask 077
umask 022
DBPASS="${VMF_P_DB_PASSWORD:-P@ssw0rd}"
ADMIN="${VMF_P_ADMIN_USER:-labo}"
ADMINPASS="${VMF_P_ADMIN_PASSWORD:-P@ssw0rd}"
VER="${VMF_P_VERSION:-}"
WEB=/var/www/glpi

# Serveur web : celui déjà présent (fonctionnalité « Serveur web » ou script Nginx/Apache), sinon Apache.
# Attention : le paquet « php » tirerait Apache ; on installe donc les modules PHP un par un.
PHPMODS="php-cli php-mysql php-intl php-gd php-curl php-mbstring php-xml php-zip php-bz2 php-ldap php-apcu php-bcmath"
if dpkg -s nginx >/dev/null 2>&1; then WEBSRV=nginx; else WEBSRV=apache; fi
echo "Installation des paquets (PHP, MariaDB, serveur web : $WEBSRV)…"
apt-get update
if [ "$WEBSRV" = nginx ]; then
  # shellcheck disable=SC2086
  apt-get install -y nginx php-fpm $PHPMODS mariadb-server curl
else
  # shellcheck disable=SC2086
  apt-get install -y apache2 libapache2-mod-php $PHPMODS mariadb-server curl
fi
systemctl enable --now mariadb

if [ -z "$VER" ]; then
  VER=$(curl -fsSL https://api.github.com/repos/glpi-project/glpi/releases/latest | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1)
fi
[ -n "$VER" ] || { echo "Impossible de connaître la dernière version de GLPI (accès Internet ?)"; exit 1; }
echo "GLPI $VER"

# Base de données (mot de passe remis à jour à chaque passage)
SQLPASS=$(printf '%s' "$DBPASS" | sed "s/'/''/g")
mysql_tzinfo_to_sql /usr/share/zoneinfo 2>/dev/null | mysql mysql || true
mysql <<SQL
CREATE DATABASE IF NOT EXISTS glpi CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS 'glpi'@'localhost' IDENTIFIED BY '${SQLPASS}';
ALTER USER 'glpi'@'localhost' IDENTIFIED BY '${SQLPASS}';
GRANT ALL PRIVILEGES ON glpi.* TO 'glpi'@'localhost';
GRANT SELECT ON mysql.time_zone_name TO 'glpi'@'localhost';
FLUSH PRIVILEGES;
SQL

# Code de GLPI : remplacé par la version demandée (la configuration et les données sont ailleurs)
current=$(cat /etc/glpi/.vmf-version 2>/dev/null || true)
if [ "$current" != "$VER" ] || [ ! -f "$WEB/bin/console" ]; then
  # Pas dans /tmp : sur Debian 13, /tmp est en mémoire (moitié de la RAM, 500 Mo pour une VM de 1 Go), trop petit
  # pour GLPI décompressé. /var/tmp est sur le disque.
  free_mb=$(df -Pm /var/tmp | awk 'NR==2{print $4}')
  [ "${free_mb:-0}" -ge 1500 ] || { echo "Place insuffisante sur le disque : ${free_mb:-?} Mo libres, 1500 Mo nécessaires (Ressources : agrandir le disque)"; exit 1; }
  echo "Téléchargement de glpi-$VER.tgz…"
  tmp=$(mktemp -d -p /var/tmp glpi.XXXXXX)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL --retry 3 -o "$tmp/glpi.tgz" "https://github.com/glpi-project/glpi/releases/download/$VER/glpi-$VER.tgz" ||
    { echo "Téléchargement impossible : la version « $VER » existe-t-elle ? (accès Internet ?)"; exit 1; }
  tar -xzf "$tmp/glpi.tgz" -C "$tmp" --no-same-owner
  mkdir -p /etc/glpi /var/lib/glpi /var/log/glpi
  if [ ! -d /var/lib/glpi/_cache ]; then cp -a "$tmp/glpi/files/." /var/lib/glpi/; fi   # première installation
  rm -rf "$WEB"; mv "$tmp/glpi" "$WEB"
fi
cat > "$WEB/inc/downstream.php" <<'PHP'
<?php
define('GLPI_CONFIG_DIR', '/etc/glpi');
if (file_exists(GLPI_CONFIG_DIR . '/local_define.php')) {
    require_once GLPI_CONFIG_DIR . '/local_define.php';
}
PHP
cat > /etc/glpi/local_define.php <<'PHP'
<?php
define('GLPI_VAR_DIR', '/var/lib/glpi');
define('GLPI_LOG_DIR', '/var/log/glpi');
PHP
chown -R root:root "$WEB"
chmod -R u=rwX,go=rX "$WEB"
chown -R www-data:www-data /etc/glpi /var/lib/glpi /var/log/glpi
chmod -R u=rwX,g=rX,o= /etc/glpi /var/lib/glpi /var/log/glpi

console() { runuser -u www-data -- php "$WEB/bin/console" "$@"; }
if [ -f /etc/glpi/config_db.php ]; then
  echo "Mise à jour de la base de GLPI…"
  console db:update --no-interaction
else
  echo "Installation de la base de GLPI…"
  console db:install --db-host=localhost --db-name=glpi --db-user=glpi --db-password="$DBPASS" \
    --default-language=fr_FR --no-interaction --force
  # Compte administrateur demandé dans le lanceur, seulement à la première installation (une mise à jour ne touche
  # pas aux mots de passe changés depuis dans GLPI). Profil 4 = Super-Admin (installation standard de GLPI).
  if [ "$ADMIN" = glpi ]; then
    console user:reset_password glpi --password="$ADMINPASS" --no-interaction
  else
    console user:create "$ADMIN" --password="$ADMINPASS" --no-interaction
    console user:grant "$ADMIN" --profile=4 --entity=0 --recursive --no-interaction
    # Un autre super-administrateur existe : le compte glpi (mot de passe connu de tous) est désactivé, pas supprimé
    # (réactivable dans Administration > Utilisateurs)
    console user:disable glpi --no-interaction && echo "Compte glpi désactivé"
  fi
  echo "Compte administrateur de GLPI : $ADMIN"
fi
echo "$VER" > /etc/glpi/.vmf-version
# Inventaire activé : les agents GLPI (script « Agent GLPI ») peuvent envoyer celui de leur machine
console config:set enabled_inventory 1 --context=inventory --no-interaction || echo "AVERTISSEMENT : inventaire non activé (Administration > Inventaire)"
# GLPI 11+ refuse les agents tant qu'aucune méthode d'authentification n'est choisie (« Authentification des agents »).
# Réseau de TP isolé : « Aucun » (les agents envoient l'inventaire sans identifiants).
console config:set auth_required none --context=inventory --no-interaction || echo "AVERTISSEMENT : choisissez « Authentification des agents » dans Administration > Inventaire"
rm -f "$WEB/install/install.php"   # sinon GLPI affiche un avertissement de sécurité

# Site GLPI (dossier public + routeur index.php), à la place du site par défaut (les fichiers de /var/www/html restent)
if [ "$WEBSRV" = nginx ]; then
  phpfpm=$(systemctl list-unit-files 'php*-fpm.service' --no-legend | awk '{print $1}' | head -1)
  systemctl enable --now "$phpfpm"
  sock=$(ls /run/php/php*-fpm.sock 2>/dev/null | head -1 || true)
  [ -n "$sock" ] || { echo "PHP-FPM ne répond pas (aucun socket dans /run/php)"; exit 1; }
  cat > /etc/nginx/sites-available/glpi <<CONF
server {
    listen 80 default_server;
    listen [::]:80 default_server;
    root /var/www/glpi/public;
    index index.php;
    location / {
        try_files \$uri /index.php\$is_args\$args;
    }
    location ~ ^/index\.php$ {
        fastcgi_pass unix:$sock;
        fastcgi_split_path_info ^(.+\.php)(/.*)$;
        include fastcgi_params;
        fastcgi_param SCRIPT_FILENAME \$document_root\$fastcgi_script_name;
    }
}
CONF
  rm -f /etc/nginx/sites-enabled/*
  ln -sf /etc/nginx/sites-available/glpi /etc/nginx/sites-enabled/glpi
  for ini in /etc/php/*/fpm/php.ini; do sed -i 's/^;\?session.cookie_httponly *=.*/session.cookie_httponly = On/' "$ini"; done
  systemctl restart "$phpfpm"
  nginx -t
  systemctl enable nginx; systemctl restart nginx
else
  cat > /etc/apache2/sites-available/glpi.conf <<'CONF'
<VirtualHost *:80>
    DocumentRoot /var/www/glpi/public
    <Directory /var/www/glpi/public>
        Require all granted
        RewriteEngine On
        RewriteCond %{HTTP:Authorization} ^(.+)$
        RewriteRule .* - [E=HTTP_AUTHORIZATION:%{HTTP:Authorization}]
        RewriteCond %{REQUEST_FILENAME} !-f
        RewriteRule ^(.*)$ index.php [QSA,L]
    </Directory>
    ErrorLog ${APACHE_LOG_DIR}/glpi-error.log
    CustomLog ${APACHE_LOG_DIR}/glpi-access.log combined
</VirtualHost>
CONF
  a2enmod -q rewrite
  a2dissite -q 000-default || true
  a2ensite -q glpi
  for ini in /etc/php/*/apache2/php.ini; do sed -i 's/^;\?session.cookie_httponly *=.*/session.cookie_httponly = On/' "$ini"; done
  systemctl enable apache2; systemctl restart apache2
fi

# Tâches automatiques de GLPI (notifications, nettoyages)
echo '*/2 * * * * www-data /usr/bin/php /var/www/glpi/front/cron.php >/dev/null 2>&1' > /etc/cron.d/glpi

code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1/ || true)
case "$code" in 200|302) ;; *) echo "GLPI ne répond pas (code HTTP : ${code:-aucun}) : voir les journaux de $WEBSRV et /var/log/glpi"; exit 1 ;; esac
echo "GLPI $VER ($WEBSRV) répond sur http://$(hostname -I | awk '{print $1}')/"
