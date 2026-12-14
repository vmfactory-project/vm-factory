# Serveur VM Factory avec Apache (certificat de l'établissement)

Le serveur ne fait que **distribuer des fichiers** (catalogue, images de VM, lanceurs) en HTTPS. Le serveur web est Apache (Caddy, utilisé pendant les premiers tests, a été retiré) ;
les lanceurs ne changent pas (ils connaissent l'autorité de l'établissement, Labo-CA).

## Mise en place (une fois)
1. Certificat délivré par l'établissement pour `vmfactory.labo.internal` → `server/certs/vmfactory.crt`
   (la clé `server/certs/vmfactory.key` est celle créée avec la demande ; elle ne quitte jamais le serveur).
2. `sudo ./tools/setup-apache.sh` : installe Apache, vérifie que le certificat va avec la clé, arrête Caddy,
   active le site `vmfactory` et teste le catalogue.

Fichiers : site `/etc/apache2/sites-available/vmfactory.conf` (modèle : `server/apache/vmfactory.conf`),
certificat `/etc/ssl/vmfactory/`, journaux `/var/log/apache2/vmfactory-*.log`, contenu publié `server/www/` du projet.

## Exploitation
* Publier une image : `./tools/vmfactory publish <id>` (rien à recharger : Apache sert directement `server/www`).
* Recompiler les lanceurs : `./tools/build-launcher.sh`.
* Renouveler le certificat : remplacer les fichiers de `/etc/ssl/vmfactory/` puis `sudo systemctl reload apache2`.
