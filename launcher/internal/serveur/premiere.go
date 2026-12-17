package serveur

// Code de première connexion (étape 2f).
//
// Quand le serveur est joignable depuis le réseau et qu'aucun compte n'existe, la page « Première connexion »
// pourrait être ouverte par n'importe quel appareil du réseau avant le propriétaire. Pour créer le premier compte,
// il faut donc un code tiré au hasard au démarrage, affiché dans le journal du serveur et par le script
// d'installation du conteneur, et écrit dans <données>/code-premiere-connexion (droits 600). Le fichier est
// supprimé dès que le premier compte est créé.

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// SetupCodeFile : nom du fichier du code, dans le dossier des données.
const SetupCodeFile = "code-premiere-connexion"

// alphabet sans caractères ambigus (0/O, 1/I/L) : 31 signes, 12 tirés = environ 59 bits.
const setupAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// SetupCode renvoie le code de première connexion : celui du fichier s'il existe, sinon un nouveau code.
func SetupCode(dir string) (string, error) {
	file := filepath.Join(dir, SetupCodeFile)
	if b, err := os.ReadFile(file); err == nil {
		if c := normalizeCode(string(b)); len(c) == 12 {
			return formatCode(c), nil
		}
	}
	raw := make([]byte, 12)
	buf := make([]byte, 1)
	for i := range raw {
		for {
			if _, err := rand.Read(buf); err != nil {
				return "", err
			}
			if int(buf[0]) < 256/len(setupAlphabet)*len(setupAlphabet) { // sans biais
				raw[i] = setupAlphabet[int(buf[0])%len(setupAlphabet)]
				break
			}
		}
	}
	code := formatCode(string(raw))
	if err := os.WriteFile(file, []byte(code+"\n"), 0o600); err != nil {
		return "", err
	}
	return code, nil
}

func formatCode(c string) string { return c[0:4] + "-" + c[4:8] + "-" + c[8:12] }

// normalizeCode : majuscules, sans espaces ni tirets (le code peut être tapé « abcd efgh jkmn »).
func normalizeCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, strings.ToUpper(s))
}

var errSetupCode = errors.New("code de première connexion incorrect : il est affiché par le script d'installation ; sur le nœud : pct exec <numéro du conteneur> -- cat /var/lib/vmfactory/code-premiere-connexion")

// checkSetupCode : vrai si aucun code n'est exigé, ou si le code donné est le bon.
func (s *Server) checkSetupCode(given string) error {
	code := s.setupCode()
	if code == "" {
		return nil
	}
	want := normalizeCode(code)
	if subtle.ConstantTimeCompare([]byte(normalizeCode(given)), []byte(want)) != 1 {
		return errSetupCode
	}
	return nil
}

// dropSetupCode : le premier compte existe, le code ne sert plus.
func (s *Server) dropSetupCode() {
	s.setupMu.Lock()
	s.SetupCode = ""
	s.setupMu.Unlock()
	if s.DataDir != "" {
		_ = os.Remove(filepath.Join(s.DataDir, SetupCodeFile))
	}
}

func (s *Server) setupCode() string {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.SetupCode
}
