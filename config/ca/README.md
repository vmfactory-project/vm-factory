# Autorité de certification embarquée dans le lanceur

Déposez ici le certificat racine (`.crt`, format PEM) de l'autorité qui a signé le certificat HTTPS de votre serveur
VM Factory, par exemple `Labo-CA.crt`. `tools/build-launcher.sh` l'embarque dans le lanceur et le propose au
téléchargement sur la page d'accueil du serveur.

Dossier vide : le lanceur utilise les certificats du système (cas d'un certificat public, Let's Encrypt par exemple).
