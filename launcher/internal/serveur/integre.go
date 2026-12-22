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

// PageHeadCSS : styles des éléments d'en-tête de la page (choix du serveur, compte, droits), que le lanceur place
// dans SON en-tête, hors de la racine isolée. Ce sont les règles de la page elle-même, préfixées par « .pxhead » :
// mêmes couleurs, mêmes états (serveur choisi, survol, « Retirer » en rouge…), sans copie à tenir à jour.
func PageHeadCSS() (string, error) {
	raw, err := webFS.ReadFile("web/index.html")
	if err != nil {
		return "", err
	}
	s := string(raw)
	i, j := strings.Index(s, "<style>"), strings.Index(s, "</style>")
	if i < 0 || j < i {
		return "", errors.New("page du conteneur : styles introuvables")
	}
	keep := []string{".srvsel", ".srvbtn", ".srvlist", ".user", ".rightsbtn", ".ro ", ".ro{", ".dot"}
	var b strings.Builder
	for _, line := range strings.Split(s[i+len("<style>"):j], "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "@") || !strings.HasPrefix(t, ".") {
			continue
		}
		hit := false
		for _, k := range keep {
			if strings.Contains(t, k) {
				hit = true
			}
		}
		if !hit {
			continue
		}
		// Chaque règle de la ligne : « sel1, sel2 { … } » -> « .pxhead sel1, .pxhead sel2 { … } »
		for _, rule := range strings.SplitAfter(t, "}") {
			k := strings.Index(rule, "{")
			if k < 0 {
				continue
			}
			sels := strings.Split(rule[:k], ",")
			for n := range sels {
				sels[n] = ".pxhead " + strings.TrimSpace(sels[n])
			}
			b.WriteString(strings.Join(sels, ", ") + " " + strings.TrimSpace(rule[k:]) + "\n")
		}
	}
	return b.String(), nil
}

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
	js = strings.Replace(js, "__VMF_PAGE_VERSION__", PageVersion, 1)
	css = strings.NewReplacer(":root", ":host", "\n  body {", "\n  :host {", ".editing ", ":host(.editing) ").Replace(css)
	// En mode intégré, l'en-tête de la page est celui du lanceur ; les écrans de connexion tiennent sous lui.
	// Mêmes marges que la partie « Local » du lanceur (contenu centré, 1840 px au plus, 24 px sur les côtés)
	css += "\n  :host { display:block; min-height:calc(100vh - 120px); --side:24px; }\n  :host main { max-width:1840px; margin:0 auto; }\n  :host header.top { display:none; }\n" +
		"  :host .gate { min-height:calc(100vh - 120px); border-top:0; }\n  :host .gate .brand, :host .gate footer { display:none; }\n" +
		"  :host footer .credit { display:none; }\n" // la signature est déjà dans l'en-tête du lanceur : en bas, seulement la version
	js = "(function () {\n" + js + "\n})();\n"
	return css, body, js, nil
}

// PageVersion : version de VM Factory (serveur et page). La page intégrée au lanceur la compare à celle du conteneur
// et avertit si elles diffèrent (lanceur ou conteneur à mettre à jour).
const PageVersion = "2i.16 (essai)"
