# Reconstruire le PDF

Prérequis : Python 3 avec markdown, playwright (chromium), pypdf et reportlab.

    python3 chrome.py "Chapitre 1 : Windows 11|Envoyer un disque au serveur et le publier|Maintenance courante|Lexique et fichiers utiles" 0.8
    python3 footer.py raw.pdf sortie.pdf "Texte du pied de page"

Fichiers : content.md (texte), build.py (assemblage, page de garde), style.css (extrait du thème), logo.png et captures, index.html (version HTML complète).
