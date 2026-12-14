#!/bin/bash
# Apache + PHP : installé ou réinstallé sans risque, page d'accueil avec le nom et l'adresse de la VM.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y apache2 php libapache2-mod-php curl
ip=$(hostname -I | awk '{print $1}')
# Page d'accueil seulement si c'est encore celle de Debian (ne pas écraser un site déjà fait par l'élève)
if [ ! -f /var/www/html/index.html ] || grep -q "Apache2 Debian Default Page" /var/www/html/index.html; then
  cat > /var/www/html/index.html <<HTML
<!doctype html><html lang="fr"><meta charset="utf-8"><title>$(hostname)</title>
<body style="font-family:sans-serif;margin:3em"><h1>$(hostname)</h1><p>Serveur web Apache — adresse ${ip:-inconnue}</p></body></html>
HTML
fi
systemctl enable apache2
systemctl restart apache2
code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1/ || true)
[ "$code" = 200 ] || { echo "Apache ne répond pas (code HTTP : ${code:-aucun})"; exit 1; }
echo "Apache répond sur http://${ip:-127.0.0.1}/ (PHP $(php -r 'echo PHP_VERSION;'))"
