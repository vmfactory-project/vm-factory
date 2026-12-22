// Package serveur : le serveur web de VM Factory (édition perso), qui affiche la page Proxmox.
//
// Il tourne sur un PC pour les essais, puis dans un conteneur sur un Proxmox (étape 2f).
// Sécurité par défaut : HTTPS seulement, aucun compte ni mot de passe par défaut (le premier compte
// est créé à la première visite), mots de passe jamais stockés en clair (PBKDF2-SHA256), blocage après
// 5 essais ratés, cookie de session protégé, en-tête X-VMF exigé sur l'API (contre les requêtes forgées
// depuis un autre site), aucune ressource externe dans la page.
//
// Réalisé par Julien CHATILLON et François FERMENT.
package serveur

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Réglages de sécurité des comptes.
const (
	pbkdf2Iterations = 600000           // recommandation OWASP pour PBKDF2-HMAC-SHA256
	minPassword      = 12               // longueur minimale d'un mot de passe
	maxFailures      = 5                // essais ratés avant blocage
	lockDuration     = 15 * time.Minute // durée du blocage
)

var validAccount = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,31}$`)

// pbkdf2 : dérivation de clé PBKDF2-HMAC-SHA256 (RFC 8018), écrite ici pour n'utiliser que la
// bibliothèque standard de Go.
func pbkdf2(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	var out []byte
	for block := uint32(1); len(out) < keyLen; block++ {
		prf.Reset()
		prf.Write(salt)
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], block)
		prf.Write(n[:])
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// hashPassword renvoie « pbkdf2-sha256$<itérations>$<sel>$<empreinte> » (base64).
func hashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	sum := pbkdf2([]byte(pw), salt, pbkdf2Iterations, 32)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iterations, enc.EncodeToString(salt), enc.EncodeToString(sum)), nil
}

// checkPassword compare un mot de passe à une empreinte, en temps constant.
func checkPassword(pw, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	enc := base64.RawStdEncoding
	salt, err2 := enc.DecodeString(parts[2])
	want, err3 := enc.DecodeString(parts[3])
	if err != nil || err2 != nil || err3 != nil || iter < 1 {
		return false
	}
	got := pbkdf2([]byte(pw), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// Account : un compte enregistré (jamais le mot de passe lui-même).
type Account struct {
	Name    string    `json:"nom"`
	Hash    string    `json:"empreinte"`
	Created time.Time `json:"cree_le"`
}

// Accounts : les comptes, enregistrés dans <données>/comptes.json (lisible par le seul service).
type Accounts struct {
	mu    sync.Mutex
	path  string
	list  []Account
	fails map[string]*failure // essais ratés, par compte et par adresse
	now   func() time.Time    // horloge (remplaçable dans les tests)
}

type failure struct {
	count int
	until time.Time
}

// ErrLocked : trop d'essais ratés.
var ErrLocked = errors.New("trop d'essais ratés : réessayez dans 15 minutes")

// OpenAccounts lit le fichier des comptes (absent = aucun compte encore).
func OpenAccounts(dir string) (*Accounts, error) {
	a := &Accounts{path: filepath.Join(dir, "comptes.json"), fails: map[string]*failure{}, now: time.Now}
	data, err := os.ReadFile(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &a.list); err != nil {
		return nil, fmt.Errorf("%s illisible : %w", a.path, err)
	}
	return a, nil
}

// Names : noms des comptes.
func (a *Accounts) Names() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []string{}
	for _, c := range a.list {
		out = append(out, c.Name)
	}
	return out
}

// Empty : vrai tant qu'aucun compte n'existe (première connexion).
func (a *Accounts) Empty() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.list) == 0
}

// Create ajoute un compte. firstOnly : refuser s'il existe déjà un compte (création à la première visite).
func (a *Accounts) Create(name, pw string, firstOnly bool) error {
	if !validAccount.MatchString(name) {
		return errors.New("nom de compte invalide : minuscules, chiffres, . _ - (2 à 32 caractères, commence par une lettre)")
	}
	if len([]rune(pw)) < minPassword {
		return fmt.Errorf("mot de passe trop court : %d caractères au moins", minPassword)
	}
	h, err := hashPassword(pw)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if firstOnly && len(a.list) > 0 {
		return errors.New("le premier compte existe déjà")
	}
	for _, acc := range a.list {
		if acc.Name == name {
			return errors.New("ce compte existe déjà")
		}
	}
	list := append(append([]Account(nil), a.list...), Account{Name: name, Hash: h, Created: a.now().UTC()})
	if err := a.save(list); err != nil {
		return err
	}
	a.list = list
	return nil
}

// SetPassword remplace le mot de passe d'un compte, après vérification de l'actuel (mêmes blocages que la connexion).
func (a *Accounts) SetPassword(name, old, pw, addr string) error {
	if len([]rune(pw)) < minPassword {
		return fmt.Errorf("mot de passe trop court : %d caractères au moins", minPassword)
	}
	if err := a.Check(name, old, addr); err != nil {
		if errors.Is(err, ErrLocked) {
			return err
		}
		return errors.New("mot de passe actuel incorrect")
	}
	if old == pw {
		return errors.New("le nouveau mot de passe est identique à l'actuel")
	}
	h, err := hashPassword(pw)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	list := append([]Account(nil), a.list...)
	for i := range list {
		if list[i].Name == name {
			list[i].Hash = h
			if err := a.save(list); err != nil {
				return err
			}
			a.list = list
			return nil
		}
	}
	return errors.New("compte introuvable")
}

// save écrit le fichier de façon sûre (fichier temporaire puis renommage), droits 600.
func (a *Accounts) save(list []Account) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := a.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, a.path)
}

// Check vérifie un mot de passe. Après 5 essais ratés pour un compte ou une adresse : blocage 15 min.
func (a *Accounts) Check(name, pw, addr string) error {
	keys := []string{"compte:" + name, "adresse:" + addr}
	a.mu.Lock()
	now := a.now()
	for _, k := range keys {
		if f := a.fails[k]; f != nil && now.Before(f.until) {
			a.mu.Unlock()
			return ErrLocked
		}
	}
	var hash string
	for _, acc := range a.list {
		if acc.Name == name {
			hash = acc.Hash
		}
	}
	a.mu.Unlock()

	ok := hash != "" && checkPassword(pw, hash)
	if hash == "" { // compte inconnu : même durée de calcul, pour ne pas révéler quels comptes existent
		checkPassword(pw, "pbkdf2-sha256$"+strconv.Itoa(pbkdf2Iterations)+"$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	for _, k := range keys {
		if ok {
			delete(a.fails, k)
			continue
		}
		f := a.fails[k]
		if f == nil || now.After(f.until) && f.count >= maxFailures {
			f = &failure{}
			a.fails[k] = f
		}
		f.count++
		if f.count >= maxFailures {
			f.until = now.Add(lockDuration)
		}
	}
	if !ok {
		return errors.New("compte ou mot de passe incorrect")
	}
	return nil
}

// Sessions : sessions ouvertes, gardées en mémoire (un redémarrage du service déconnecte tout le monde).
//
// Comme Proxmox : une session reste valable tant que la page est ouverte (elle se rafraîchit toute seule), et
// expire après « idle » sans activité (page fermée). En plus, elle a une durée de vie maximale (« max ») :
// au-delà, il faut se reconnecter, même si la page est restée ouverte.
type Sessions struct {
	mu   sync.Mutex
	list map[string]session
	idle time.Duration
	max  time.Duration
	now  func() time.Time
}

type session struct {
	account string
	expires time.Time // fin si aucune activité d'ici là
	limit   time.Time // fin quoi qu'il arrive
}

// Durées par défaut : 2 heures sans activité (comme Proxmox), reconnexion obligatoire toutes les 24 heures.
const (
	SessionIdle = 2 * time.Hour
	SessionMax  = 24 * time.Hour
)

// NewSessions : sessions valables idle après la dernière activité, et max au plus après la connexion.
func NewSessions(idle, max time.Duration) *Sessions {
	return &Sessions{list: map[string]session{}, idle: idle, max: max, now: time.Now}
}

// Open crée une session et renvoie son jeton (256 bits aléatoires).
func (s *Sessions) Open(account string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.list[tok] = session{account: account, expires: now.Add(s.idle), limit: now.Add(s.max)}
	return tok, nil
}

// Get renvoie le compte d'une session valide et prolonge celle-ci.
func (s *Sessions) Get(tok string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se, ok := s.list[tok]
	now := s.now()
	if !ok || now.After(se.expires) || now.After(se.limit) {
		delete(s.list, tok)
		return "", false
	}
	se.expires = now.Add(s.idle)
	s.list[tok] = se
	return se.account, true
}

// Close ferme une session (déconnexion).
func (s *Sessions) Close(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.list, tok)
}

// CloseOthers ferme toutes les sessions d'un compte, sauf celle-ci (mot de passe changé).
func (s *Sessions) CloseOthers(account, keep string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tok, se := range s.list {
		if se.account == account && tok != keep {
			delete(s.list, tok)
		}
	}
}
