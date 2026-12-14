#!/bin/bash
# Remplace Caddy par Apache pour servir VM Factory, avec le certificat délivré par l'établissement.
# À lancer depuis le dossier du projet :  sudo ./tools/setup-apache.sh
# Prérequis : server/certs/vmfactory.crt (certificat de l'établissement) et server/certs/vmfactory.key (clé de la demande).
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Lancez ce script avec sudo."; exit 1; }
cd "$(dirname "$0")/.."
ROOT=$(pwd); WWW="$ROOT/server/www"
for f in server/certs/vmfactory.crt server/certs/vmfactory.key; do [ -s "$f" ] || { echo "Fichier manquant : $f"; exit 1; }; done
# Le certificat et la clé doivent aller ensemble
if [ "$(openssl x509 -in server/certs/vmfactory.crt -noout -pubkey | sha256sum)" != "$(openssl pkey -in server/certs/vmfactory.key -pubout | sha256sum)" ]; then
  echo "Le certificat ne correspond pas à la clé server/certs/vmfactory.key (était-ce bien la demande faite sur ce serveur ?)"; exit 1
fi
openssl x509 -in server/certs/vmfactory.crt -noout -subject -issuer -enddate -ext subjectAltName

apt-get update
apt-get install -y apache2
a2enmod ssl headers deflate alias >/dev/null

install -d -m 755 /etc/ssl/vmfactory
install -m 644 server/certs/vmfactory.crt /etc/ssl/vmfactory/vmfactory.crt
install -m 600 server/certs/vmfactory.key /etc/ssl/vmfactory/vmfactory.key

# Apache (utilisateur www-data) doit pouvoir traverser les dossiers jusqu'à server/www (sans pouvoir les lister)
d="$WWW"; while [ "$d" != "/" ]; do chmod o+x "$d"; d=$(dirname "$d"); done
chmod -R o+rX "$WWW"

# Ancien serveur Caddy (tests) : libère les ports 80 et 443 s'il tourne encore
if command -v docker >/dev/null; then docker rm -f vmfactory-web labfactory-web >/dev/null 2>&1 || true; fi

sed "s#@WWW@#$WWW#g" server/apache/vmfactory.conf > /etc/apache2/sites-available/vmfactory.conf
a2dissite 000-default >/dev/null 2>&1 || true
a2ensite vmfactory >/dev/null
apachectl configtest
systemctl restart apache2
systemctl enable apache2 >/dev/null

echo; echo "Test :"
curl -s --cacert config/ca/Labo-CA.crt --resolve vmfactory.labo.internal:443:127.0.0.1 \
  -o /dev/null -w "catalog.json : HTTP %{http_code}\n" https://vmfactory.labo.internal/catalog.json
