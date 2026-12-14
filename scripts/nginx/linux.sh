#!/bin/bash
# Nginx : installé ou réinstallé (sans risque si déjà présent), page d'accueil avec le nom et l'adresse de la VM.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y nginx
ip=$(hostname -I | awk '{print $1}')
cat > /var/www/html/index.html <<HTML
<!doctype html><html lang="fr"><meta charset="utf-8"><title>$(hostname)</title>
<body style="font-family:sans-serif;margin:3em"><h1>$(hostname)</h1><p>Serveur web Nginx — adresse ${ip:-inconnue}</p></body></html>
HTML
systemctl enable nginx
systemctl restart nginx
code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1/ || true)
[ "$code" = 200 ] || { echo "Nginx ne répond pas (code HTTP : ${code:-aucun})"; exit 1; }
echo "Nginx répond sur http://${ip:-127.0.0.1}/"
