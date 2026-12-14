#!/bin/bash
# Vérifie le projet VM Factory SANS rien modifier ni rien créer dans l'hyperviseur.
# À lancer après chaque modification, et avant de livrer ou d'appliquer une nouvelle version.
#
# Usage : ./tools/verifier.sh [dossier-du-projet]      (par défaut : le projet qui contient ce script)
# Résultat : 0 = tout est bon ; 1 = au moins un problème (détaillé à l'écran, ligne [ÉCHEC]).
#
# Ce qui est vérifié :
#   1. syntaxe de tous les scripts shell (.sh) et de l'outil professeur (tools/vmfactory) ;
#   2. lecture de tous les template.toml, feature.toml et script.toml, avec les mêmes règles que « vmfactory catalog » ;
#   3. lanceur Go : compilation, « go vet » et tests automatiques (si Go est installé) ;
#   4. facultatif, si les outils sont présents : JavaScript de l'interface (node) et scripts PowerShell (pwsh).
set -u
ROOT=$(cd "${1:-$(dirname "$0")/..}" && pwd) || exit 1
cd "$ROOT" || exit 1
TMP=$(mktemp -d)
CA_CREATED=""
cleanup() { rm -rf "$TMP"; [ -n "$CA_CREATED" ] && rm -f "$CA_CREATED"; }
trap cleanup EXIT

nb_ok=0; nb_ko=0
ok()   { echo "  [OK]     $1"; nb_ok=$((nb_ok + 1)); }
ko()   { echo "  [ÉCHEC]  $1"; nb_ko=$((nb_ko + 1)); }
info() { echo "  [--]     $1"; }
show() { sed 's/^/           /' "$1" | head -n 20; }   # affiche le détail d'une erreur, en retrait

echo "Vérification de $ROOT"

# ---------------------------------------------------------------- 1. syntaxe des scripts
echo; echo "1. Syntaxe des scripts"
bad=0
while IFS= read -r -d '' f; do
  if ! bash -n "$f" 2>"$TMP/err"; then ko "${f#./}"; show "$TMP/err"; bad=1; fi
done < <(find . -path ./work -prune -o -path ./server/www -prune -o -name '*.sh' -print0)
[ $bad = 0 ] && ok "scripts shell (.sh)"
if python3 -I -c 'import ast,sys; ast.parse(open(sys.argv[1], encoding="utf-8").read(), sys.argv[1])' tools/vmfactory 2>"$TMP/err"
then ok "tools/vmfactory (Python)"; else ko "tools/vmfactory (Python)"; show "$TMP/err"; fi

# ---------------------------------------------------------------- 2. fichiers .toml
echo; echo "2. Modèles, fonctionnalités et scripts (fichiers .toml)"
# On réutilise les fonctions de tools/vmfactory : les règles vérifiées sont exactement celles de « vmfactory catalog ».
if python3 -I - "$ROOT" >"$TMP/toml" 2>&1 <<'EOF'
import sys, importlib.util, importlib.machinery
from pathlib import Path
root = Path(sys.argv[1])
sys.dont_write_bytecode = True
loader = importlib.machinery.SourceFileLoader("vmf", str(root / "tools" / "vmfactory"))
spec = importlib.util.spec_from_loader("vmf", loader)
vmf = importlib.util.module_from_spec(spec)
loader.exec_module(vmf)
errors = 0
def check(label, fn, *a):
    global errors
    try:
        return fn(*a)
    except SystemExit as e:          # tools/vmfactory signale ses erreurs par die() / SystemExit
        print(f"ÉCHEC {label} : {e.code if not isinstance(e.code, int) else 'voir message ci-dessus'}"); errors += 1
    except Exception as e:
        print(f"ÉCHEC {label} : {type(e).__name__} : {e}"); errors += 1
ids = set()
for tid in vmf.all_template_ids():
    check(f"templates/{tid}", vmf.load_template, tid)
features = []
for d in sorted((root / "features").glob("*")):
    if (d / "feature.toml").exists():
        f = check(f"features/{d.name}", vmf.read_feature, d)
        if f: features.append(f); ids.add(f["id"])
scripts = []
for d in sorted((root / "scripts").glob("*")):
    if (d / "script.toml").exists():
        s = check(f"scripts/{d.name}", vmf.read_script, d)
        if s: scripts.append(s); ids.add(s["id"])
# Une incompatibilité (« conflicts ») doit viser un script ou une fonctionnalité qui existe : sinon c'est une faute de frappe.
for item in features + scripts:
    for c in item["conflicts"]:
        if c not in ids:
            print(f"ÉCHEC {item['id']} : conflicts = « {c} » ne correspond à aucun script ni fonctionnalité"); errors += 1
print(f"{len(vmf.all_template_ids())} modèle(s), {len(features)} fonctionnalité(s), {len(scripts)} script(s) lus")
sys.exit(1 if errors else 0)
EOF
then ok "$(tail -n 1 "$TMP/toml")"; else ko "fichiers .toml"; show "$TMP/toml"; fi

# ---------------------------------------------------------------- 3. lanceur Go
echo; echo "3. Lanceur (Go)"
if command -v go >/dev/null; then
  info "$(go version)"
  # Le certificat embarqué (ca.pem) est créé par build-launcher.sh et n'est pas dans git : un fichier vide suffit aux tests.
  if [ ! -e launcher/internal/fetch/ca.pem ]; then : > launcher/internal/fetch/ca.pem; CA_CREATED="$ROOT/launcher/internal/fetch/ca.pem"; fi
  (cd launcher && go build -o /dev/null . ) >"$TMP/err" 2>&1 && ok "compilation" || { ko "compilation"; show "$TMP/err"; }
  (cd launcher && GOOS=windows go build -o /dev/null . ) >"$TMP/err" 2>&1 && ok "compilation pour Windows" || { ko "compilation pour Windows"; show "$TMP/err"; }
  (cd launcher && go vet ./... ) >"$TMP/err" 2>&1 && ok "go vet (erreurs fréquentes)" || { ko "go vet"; show "$TMP/err"; }
  if (cd launcher && go test ./... ) >"$TMP/err" 2>&1; then ok "tests automatiques ($(grep -c '^ok' "$TMP/err") paquets)"
  else ko "tests automatiques"; grep -v '^ok\|no test files' "$TMP/err" > "$TMP/err2"; show "$TMP/err2"; fi
  unformatted=$(cd launcher && gofmt -l . 2>/dev/null)
  [ -z "$unformatted" ] && ok "présentation du code (gofmt)" || info "présentation à reprendre (sans gravité) : gofmt -w $(echo $unformatted)"
else
  ko "Go absent : impossible de vérifier le lanceur (sudo apt install golang-go)"
fi

# ---------------------------------------------------------------- 4. facultatif
echo; echo "4. Vérifications facultatives"
if command -v node >/dev/null; then
  # extrait le script de la page de l'interface et vérifie sa syntaxe
  sed -n '/^<script>$/,/^<\/script>$/p' launcher/internal/ui/web/index.html | sed '1d;$d' > "$TMP/ui.js"
  node --check "$TMP/ui.js" 2>"$TMP/err" && ok "JavaScript de l'interface" || { ko "JavaScript de l'interface (launcher/internal/ui/web/index.html)"; show "$TMP/err"; }
else
  info "node absent : JavaScript de l'interface non vérifié"
fi
if command -v pwsh >/dev/null; then
  bad=0
  while IFS= read -r -d '' f; do
    if ! pwsh -NoProfile -Command '$e=$null; [void][System.Management.Automation.Language.Parser]::ParseFile($args[0],[ref]$null,[ref]$e); if($e){$e|%{"ligne $($_.Extent.StartLineNumber) : $($_.Message)"}; exit 1}' "$f" >"$TMP/err" 2>&1
    then ko "${f#./}"; show "$TMP/err"; bad=1; fi
  done < <(find . -path ./work -prune -o -path ./server/www -prune -o -name '*.ps1' -print0)
  [ $bad = 0 ] && ok "scripts PowerShell (.ps1)"
else
  info "pwsh absent : scripts PowerShell non vérifiés"
fi

echo
if [ $nb_ko = 0 ]; then echo "RÉSULTAT : tout est bon ($nb_ok vérifications)."; exit 0
else echo "RÉSULTAT : $nb_ko problème(s) à corriger (lignes [ÉCHEC] ci-dessus)."; exit 1; fi
