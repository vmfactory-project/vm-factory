#!/bin/bash
# Compile le lanceur (Windows + Linux) avec l'adresse du dossier d'images (url de config/vmfactory.toml) embarquée.
# Prérequis : Go 1.22+. En HTTPS, le lanceur fait confiance aux certificats du système (option -ca pour une
# autorité privée).
set -euo pipefail
cd "$(dirname "$0")/.."
# Sans config/vmfactory.toml (cas général) : aucune adresse embarquée, le lanceur garde sa valeur par défaut et la
# « Source des images » se choisit dans le lanceur. OUT : dossier de sortie (server/www/launcher par défaut).
URL=""
[ -f config/vmfactory.toml ] && URL=$(python3 -c 'import tomllib;print(tomllib.load(open("config/vmfactory.toml","rb"))["server"]["url"])')
OUT=${OUT:-server/www/launcher}
case "$OUT" in /*) ;; *) OUT="$PWD/$OUT" ;; esac
SERVERFLAG=""
[ -n "$URL" ] && SERVERFLAG="-X main.defaultServer=$URL"
mkdir -p "$OUT"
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
  GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "$strip $SERVERFLAG -X main.launcherVersion=$VERSION" -o "$OUT/vmfactory-$os-$arch$ext" . ||
    { [ -f rsrc_windows_amd64.syso ] && echo "Nouvel essai sans les ressources Windows" && rm -f rsrc_windows_amd64.syso &&
      GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "$strip $SERVERFLAG -X main.launcherVersion=$VERSION" -o "$OUT/vmfactory-$os-$arch$ext" .; }
  rm -f rsrc_windows_amd64.syso
done
cd "$OUT" && sha256sum vmfactory-* > SHA256SUMS && cat SHA256SUMS
printf '{"version": "%s"}\n' "$VERSION" > version.json
if [ -n "$URL" ]; then echo "Version du lanceur : $VERSION (lancez ./tools/vmfactory catalog pour la publier)"; else echo "Version du lanceur : $VERSION"; fi
