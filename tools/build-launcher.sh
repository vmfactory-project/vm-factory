#!/bin/bash
# Compile le lanceur étudiant (Windows + Linux) avec l'adresse du serveur et le certificat racine EMBARQUÉS.
# Prérequis : Go 1.22+ ; certificat de l'établissement dans config/ca/.
set -euo pipefail
cd "$(dirname "$0")/.."
URL=$(python3 -c 'import tomllib;print(tomllib.load(open("config/vmfactory.toml","rb"))["server"]["url"])')
OUT=server/www/launcher
mkdir -p "$OUT"
# Autorité embarquée dans le lanceur : celle de l'établissement (config/ca/*.crt), qui a signé le certificat du serveur.
: > launcher/internal/fetch/ca.pem
for c in config/ca/*.crt; do
  [ -s "$c" ] || continue
  cat "$c" >> launcher/internal/fetch/ca.pem; echo >> launcher/internal/fetch/ca.pem
  echo "Certificat racine embarqué : $(openssl x509 -in "$c" -noout -subject)"
done
[ -s launcher/internal/fetch/ca.pem ] || echo "AVERTISSEMENT : aucun certificat racine -> le lanceur utilisera les certificats du système."
# Certificat de l'établissement proposé au téléchargement (page d'accueil du serveur)
mkdir -p server/www/ca && cp config/ca/*.crt server/www/ca/ 2>/dev/null || true
# Version du lanceur (date UTC de compilation) : embarquée dans l'exécutable et publiée dans version.json ; un lanceur
# plus ancien que celui du serveur affiche un bandeau « nouvelle version disponible ».
VERSION=$(TZ=Europe/Paris date +%Y%m%d.%H%M)   # heure de Paris : c'est celle affichée dans le lanceur
cd launcher
for target in windows/amd64 linux/amd64; do
  os=${target%/*}; arch=${target#*/}
  ext=""; [ "$os" = windows ] && ext=".exe"
  echo "Compilation $os/$arch -> $OUT/vmfactory-$os-$arch$ext"
  strip="-s -w"
  rm -f rsrc_windows_amd64.syso
  if [ "$os" = windows ]; then
    # Exécutable Windows : symboles gardés et ressources (icône, éditeur, manifeste « asInvoker ») : un programme
    # anonyme et dépouillé est plus souvent pris à tort pour un virus. La console est cachée par le lanceur lui-même.
    strip=""
    if command -v x86_64-w64-mingw32-windres >/dev/null; then
      sed -e "s/@BUILD@/$(date +%j)/g" -e "s/@DATE@/$(date +%Y-%m-%d)/g" winres/vmfactory.rc > winres/build.rc
      (cd winres && x86_64-w64-mingw32-windres -O coff -o ../rsrc_windows_amd64.syso build.rc) || { echo "AVERTISSEMENT : ressources Windows non compilées"; rm -f rsrc_windows_amd64.syso; }
      rm -f winres/build.rc
    else
      echo "AVERTISSEMENT : x86_64-w64-mingw32-windres absent (sudo apt install -y gcc-mingw-w64-x86-64) : exécutable sans icône ni éditeur"
    fi
  fi
  GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "$strip -X main.defaultServer=$URL -X main.launcherVersion=$VERSION" -o "../$OUT/vmfactory-$os-$arch$ext" . ||
    { [ -f rsrc_windows_amd64.syso ] && echo "Nouvel essai sans les ressources Windows" && rm -f rsrc_windows_amd64.syso &&
      GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "$strip -X main.defaultServer=$URL -X main.launcherVersion=$VERSION" -o "../$OUT/vmfactory-$os-$arch$ext" .; }
  rm -f rsrc_windows_amd64.syso
done
cd ../"$OUT" && sha256sum vmfactory-* > SHA256SUMS && cat SHA256SUMS
printf '{"version": "%s"}\n' "$VERSION" > version.json
echo "Version du lanceur : $VERSION (lancez ./tools/vmfactory catalog pour la publier)"
