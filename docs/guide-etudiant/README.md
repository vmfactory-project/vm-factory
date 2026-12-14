# Reconstruire le PDF

Prérequis : Python 3 avec markdown, playwright (chromium), pypdf et reportlab.

    python3 chrome.py "Étape 4 : découvrir la page du lanceur|Étape 7 : ajouter des logiciels dans vos machines" 0.8
    python3 footer.py raw.pdf sortie.pdf "Texte du pied de page"

Fichiers : content.md (texte), build.py (assemblage, page de garde), style.css (extrait du thème), logo.png et captures, index.html (version HTML complète).
