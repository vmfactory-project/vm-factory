package serveur

// Page du conteneur affichée DANS le lanceur local (onglet « Proxmox », étape 2g.3), sans cadre ni second en-tête.
//
// La page reste une seule source (web/index.html), servie telle quelle par le conteneur. Pour le lanceur, elle est
// découpée en trois parties :
//   - css  : ses styles, ramenés à sa racine isolée (shadow DOM) : :root et body deviennent :host, la classe
//     « editing » (mode Disposition) est posée sur l'hôte ; aucun style ne déborde sur le lanceur, et inversement ;
//   - body : son contenu (écrans de connexion, tableau de bord, fenêtres) ;
//   - js   : son script, enfermé dans une fonction (ses noms ne rencontrent pas ceux du lanceur). Il démarre en
//     « mode intégré » : il lit window.VMF_INTEGRE (racine, préfixe du relais, en-têtes à ajouter aux appels).

import (
	"errors"
	"strings"
)

// PageEnglish : dictionnaire anglais de la page (web/en.json : {"dict": {fr: en}, "patterns": [[regex, remplacement, drapeaux]]}).
func PageEnglish() ([]byte, error) { return webFS.ReadFile("web/en.json") }

// PageParts renvoie les trois parties de la page pour le lanceur.
func PageParts() (css, body, js string, err error) {
	raw, err := webFS.ReadFile("web/index.html")
	if err != nil {
		return "", "", "", err
	}
	s := string(raw)
	cut := func(from, to string, last bool) (string, error) {
		i := strings.Index(s, from)
		if last {
			i = strings.LastIndex(s, from)
		}
		if i < 0 {
			return "", errors.New("page du conteneur : " + from + " introuvable")
		}
		rest := s[i+len(from):]
		j := strings.Index(rest, to)
		if j < 0 {
			return "", errors.New("page du conteneur : " + to + " introuvable")
		}
		return rest[:j], nil
	}
	if css, err = cut("<style>", "</style>", false); err != nil {
		return
	}
	if body, err = cut("<body>", "<script>", false); err != nil {
		return
	}
	if js, err = cut("<script>", "</script>", true); err != nil {
		return
	}
	css = strings.NewReplacer(":root", ":host", "\n  body {", "\n  :host {", ".editing ", ":host(.editing) ").Replace(css)
	// En mode intégré, l'en-tête de la page est celui du lanceur ; les écrans de connexion tiennent sous lui.
	css += "\n  :host { display:block; min-height:calc(100vh - 120px); }\n  :host header.top { display:none; }\n" +
		"  :host .gate { min-height:calc(100vh - 120px); border-top:0; }\n  :host .gate .brand, :host .gate footer { display:none; }\n"
	js = "(function () {\n" + js + "\n})();\n"
	return css, body, js, nil
}
