// Package pve parle à l'API d'un serveur Proxmox VE (version 9) pour y créer les VM de VM Factory.
//
// Principe :
//   - chaque image est un MODÈLE Proxmox (template), fabriqué une fois à la main ;
//   - chaque VM créée est un CLONE LIÉ de ce modèle, rangé dans le pool « vmfactory » ;
//   - le CD de configuration LABCFG (le même que pour VirtualBox et VMware) est envoyé sur le stockage ISO ;
//   - le lanceur s'authentifie avec un jeton d'API dont les droits sont limités à ce pool.
//
// Bibliothèque standard de Go uniquement (net/http, encoding/json) : aucune dépendance à installer.
//
// Réalisé par Julien CHATILLON et François FERMENT.
package pve

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config : contenu du fichier proxmox.toml (exemple commenté : config/proxmox.example.toml).
type Config struct {
	Name      string // nom affiché (ex. « Mon Proxmox ») ; par défaut : le nom du nœud
	VMStorage string // stockage des disques des VM, affiché sur le tableau de bord (par défaut « local-lvm »)
	// Jeton d'AUDIT (étape 2d), séparé de celui qui crée les VM : compte vmfactory-audit@pve, lecture seule
	// (PVEAuditor) plus le seul droit de sauvegarder. Facultatif : sans lui, l'audit propose de le configurer.
	AuditTokenID     string
	AuditTokenSecret string
	// Jeton de MISE À JOUR (étape 2d.4) : compte vmfactory-maj@pve, rôle VMFactoryUpdate sur le seul pool. Il peut
	// lancer des commandes dans les VM du pool (root dans ces VM) : facultatif, à part, avec une date d'expiration.
	MajTokenID     string
	MajTokenSecret string
	ModelUser      string // compte qui existe DANS les modèles (preparer.sh --proxmox --compte, par défaut « user ») : l'agent le renomme
	URL            string // https://192.0.2.10:8006
	Node           string // nom du nœud Proxmox (affiché dans l'interface web, ex. « pve »)
	Pool           string // pool qui contient les modèles et les VM de VM Factory
	ISOStorage     string // stockage qui accepte les images ISO (en général « local »)
	TokenID        string // vmfactory@pve!lanceur
	TokenSecret    string // secret du jeton (affiché une seule fois à sa création)
	Fingerprint    string // empreinte SHA-256 du certificat du serveur (AA:BB:…)
	WANBridge      string // pont des cartes « nat » et « bridged » du plan (réseau de la box), ex. vmbr0
	VMIDMin        int    // plage de numéros réservée aux VM de VM Factory
	VMIDMax        int
	// Bridges : réseau interne du plan (lan_server…) -> pont Proxmox (vmbr101…). Section [reseaux] du fichier.
	Bridges map[string]string
	// Addressing : adressage de chaque réseau interne, « CIDR passerelle » (ex. « 10.10.10.0/24 10.10.10.1 »).
	// Section [adressage] du fichier ; réseau absent = adressage par défaut (DefaultSubnets).
	Addressing map[string]string
	// ReadOnly : serveur en lecture seule, réglé dans la page (clé lecture_seule). VM Factory y affiche le tableau
	// de bord et l'audit, mais n'y écrit rien : le client refuse toute requête autre qu'une lecture (client.go).
	ReadOnly bool
	// Adopted : VM du pool hors de la plage confiées une à une à VM Factory (bouton « Adopter »), clé vm_adoptees
	// (« 320,346 »). Elles sont traitées comme celles de la plage.
	Adopted []int
	// DeleteOK : VM adoptées HORS du pool dont l'utilisateur a explicitement activé la suppression (clé vm_suppression).
	DeleteOK []int
	// ModelPools : pools supplémentaires où chercher des MODÈLES (clé pools_modeles, « tpl,commun »). Les VM créées
	// restent dans Pool ; VM Factory ne touche à rien d'autre dans ces pools.
	ModelPools []string
	// PfSenses : pfSense créés par VM Factory sur ce serveur, par numéro de VM (clés pfsense_<numéro>, voir PfSense).
	PfSenses map[int]PfSense
	// BridgeNames : noms lisibles donnés aux ponts dans la page (section [ponts], « et161a = "transit" »).
	BridgeNames map[string]string
	// ConsoleURL : adresse de Proxmox pour le NAVIGATEUR (bouton « Console »), si elle diffère de URL, celle que
	// le serveur VM Factory utilise (ex. adresse Tailscale du nœud pour un accès à distance). Clé url_console.
	ConsoleURL string
	legacyPf   struct {
		vm   int
		nets []string
		dhcp map[string]string
	}
}

// legacyPfSense : convertit le pfSense unique des versions 2i.6 (pfsense_vm, pfsense_reseaux, pfsense_dhcp,
// réseaux [reseaux]/[adressage]) en entrée de PfSenses.
func (c *Config) legacyPfSense() {
	if c.legacyPf.vm == 0 {
		return
	}
	defaults := map[string][2]string{"lan_server": {"10.10.10.0/24", "10.10.10.1"}, "lan_client": {"10.10.20.0/24", "10.10.20.1"}, "lan_dmz": {"10.10.30.0/24", "10.10.30.1"}}
	p := PfSense{WAN: c.WANBridge}
	for _, n := range c.legacyPf.nets {
		a := defaults[n]
		if f := strings.Fields(c.Addressing[n]); len(f) == 2 {
			a = [2]string{f[0], f[1]}
		}
		if c.Bridges[n] != "" {
			p.Ifaces = append(p.Ifaces, PfIface{Bridge: c.Bridges[n], CIDR: a[0], IP: a[1], DHCP: c.legacyPf.dhcp[n]})
		}
	}
	if len(p.Ifaces) > 0 {
		if c.PfSenses == nil {
			c.PfSenses = map[int]PfSense{}
		}
		if _, ok := c.PfSenses[c.legacyPf.vm]; !ok {
			c.PfSenses[c.legacyPf.vm] = p
		}
	}
	c.legacyPf.vm = 0
}

// IsModelPool : modèles acceptés depuis ce pool (pool principal ou pool de modèles ajouté).
func (c Config) IsModelPool(pool string) bool {
	if pool != "" && pool == c.Pool {
		return true
	}
	for _, p := range c.ModelPools {
		if p == pool {
			return true
		}
	}
	return false
}

// CanDelete : VM Factory peut-il supprimer cette VM ? Dans son pool, oui ; hors du pool, seulement après activation.
func (c Config) CanDelete(g Guest) bool {
	if g.Pool == c.Pool {
		return true
	}
	for _, id := range c.DeleteOK {
		if id == g.VMID {
			return c.HasAdopted(id)
		}
	}
	return false
}

// HasAdopted : VM confiée une à une à VM Factory (bouton « Adopter »), dans le pool ou hors du pool.
func (c Config) HasAdopted(vmid int) bool {
	for _, id := range c.Adopted {
		if id == vmid {
			return true
		}
	}
	return false
}

// Manages : VM Factory peut-il agir sur cette VM ? Dans son pool : plage ou adoption. HORS de son pool : seulement
// si elle a été adoptée, même quand son numéro est dans la plage.
func (c Config) Manages(g Guest) bool {
	if g.Template == 1 || g.Type == "lxc" {
		return false
	}
	return c.HasAdopted(g.VMID) || g.Pool == c.Pool && c.InScope(g.VMID)
}

// InScope : VM confiée à VM Factory (dans la plage, ou adoptée une à une).
func (c Config) InScope(vmid int) bool {
	if vmid >= c.VMIDMin && vmid <= c.VMIDMax {
		return true
	}
	return c.HasAdopted(vmid)
}

// LoadConfig lit un fichier proxmox.toml.
//
// Seule une petite partie du format TOML est comprise, ce qui suffit à ce fichier :
// lignes « cle = "texte" » ou « cle = nombre », commentaires après #, et sections [nom].
func LoadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("fichier de configuration Proxmox illisible : %w", err)
	}
	defer f.Close()

	cfg := Config{Bridges: map[string]string{}, Addressing: map[string]string{}, BridgeNames: map[string]string{}}
	section := ""
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(stripComment(sc.Text()))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		if !ok {
			return Config{}, fmt.Errorf("%s, ligne %d : « cle = valeur » attendu", path, n)
		}
		key, raw = strings.TrimSpace(key), strings.TrimSpace(raw)
		val, isText := raw, false
		if len(raw) >= 2 && strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`) {
			val, isText = raw[1:len(raw)-1], true
		}
		if section == "reseaux" { // réseau du plan -> pont Proxmox
			cfg.Bridges[key] = val
			continue
		}
		if section == "adressage" { // réseau du plan -> « CIDR passerelle »
			cfg.Addressing[key] = val
			continue
		}
		if section == "ponts" { // pont -> nom lisible
			cfg.BridgeNames[key] = val
			continue
		}
		if section != "" {
			return Config{}, fmt.Errorf("%s, ligne %d : section [%s] inconnue (seules [reseaux], [adressage] et [ponts] existent)", path, n, section)
		}
		if err := cfg.set(key, val, isText); err != nil {
			return Config{}, fmt.Errorf("%s, ligne %d : %w", path, n, err)
		}
	}
	if err := sc.Err(); err != nil {
		return Config{}, err
	}
	cfg.legacyPfSense()
	if cfg.ModelUser == "" {
		// Fichier écrit avant l'étape 2b.4 (sans compte_modele) : ses modèles ont été préparés avec l'ancien
		// compte par défaut « labo ». Les serveurs ajoutés depuis la page ont toujours la clé compte_modele.
		cfg.ModelUser = "labo"
	}
	cfg.SetDefaults() // nom, vm_storage (« local-lvm »), compte_modele (« user », compte de preparer.sh --proxmox)
	return cfg, cfg.Check()
}

// stripComment retire un commentaire (# …) qui n'est pas entre guillemets.
func stripComment(s string) string {
	inText := false
	for i, c := range s {
		switch {
		case c == '"':
			inText = !inText
		case c == '#' && !inText:
			return s[:i]
		}
	}
	return s
}

func (c *Config) set(key, val string, isText bool) error {
	text := map[string]*string{
		"nom": &c.Name, "vm_storage": &c.VMStorage, "compte_modele": &c.ModelUser,
		"audit_token_id": &c.AuditTokenID, "audit_token_secret": &c.AuditTokenSecret,
		"maj_token_id": &c.MajTokenID, "maj_token_secret": &c.MajTokenSecret,
		"url": &c.URL, "url_console": &c.ConsoleURL, "node": &c.Node, "pool": &c.Pool, "iso_storage": &c.ISOStorage,
		"token_id": &c.TokenID, "token_secret": &c.TokenSecret, "fingerprint": &c.Fingerprint, "wan_bridge": &c.WANBridge,
	}
	num := map[string]*int{"vmid_min": &c.VMIDMin, "vmid_max": &c.VMIDMax}
	if key == "vm_adoptees" || key == "vm_suppression" {
		if !isText {
			return fmt.Errorf("%s : liste de numéros entre guillemets attendue (ex. \"320,346\")", key)
		}
		ids := []int{}
		for _, f := range strings.Split(val, ",") {
			if f = strings.TrimSpace(f); f == "" {
				continue
			}
			v, err := strconv.Atoi(f)
			if err != nil || v < 100 {
				return fmt.Errorf("%s : numéro de VM invalide « %s »", key, f)
			}
			ids = append(ids, v)
		}
		if key == "vm_suppression" {
			c.DeleteOK = ids
		} else {
			c.Adopted = ids
		}
		return nil
	}
	if key == "pools_modeles" {
		if !isText {
			return fmt.Errorf("%s : liste de pools entre guillemets attendue (ex. \"modeles,commun\")", key)
		}
		c.ModelPools = nil
		for _, f := range strings.Split(val, ",") {
			if f = strings.TrimSpace(f); f != "" {
				if !ValidPoolName(f) {
					return fmt.Errorf("%s : nom de pool invalide « %s »", key, f)
				}
				c.ModelPools = append(c.ModelPools, f)
			}
		}
		return nil
	}
	switch key { // pfSense unique des versions 2i.6 : converti à la fin de la lecture (legacyPfSense)
	case "pfsense_vm":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("%s : nombre attendu", key)
		}
		c.legacyPf.vm = n
		return nil
	case "pfsense_reseaux", "pfsense_dhcp":
		for _, f := range strings.Split(val, ",") {
			if f = strings.TrimSpace(f); f == "" {
				continue
			}
			if key == "pfsense_reseaux" {
				c.legacyPf.nets = append(c.legacyPf.nets, f)
			} else if n, rng, ok := strings.Cut(f, ":"); ok {
				if c.legacyPf.dhcp == nil {
					c.legacyPf.dhcp = map[string]string{}
				}
				c.legacyPf.dhcp[n] = rng
			}
		}
		return nil
	}
	if strings.HasPrefix(key, "pfsense_") { // pfSense de VM Factory : pfsense_<numéro> = "wan=…;em1=…"
		id, err := strconv.Atoi(strings.TrimPrefix(key, "pfsense_"))
		if err != nil || !isText {
			return fmt.Errorf("%s : pfsense_<numéro> = \"wan=<pont>;em1=<pont>|<réseau>|<adresse>|<plage DHCP>\" attendu", key)
		}
		p, err := ParsePfSense(val)
		if err != nil {
			return fmt.Errorf("%s : %w", key, err)
		}
		if c.PfSenses == nil {
			c.PfSenses = map[int]PfSense{}
		}
		c.PfSenses[id] = p
		return nil
	}
	if key == "lecture_seule" {
		if isText || (val != "true" && val != "false") {
			return fmt.Errorf("%s : true ou false attendu (sans guillemets)", key)
		}
		c.ReadOnly = val == "true"
		return nil
	}
	if p, ok := text[key]; ok {
		if !isText {
			return fmt.Errorf("%s : texte entre guillemets attendu", key)
		}
		*p = val
		return nil
	}
	if p, ok := num[key]; ok {
		v, err := strconv.Atoi(val)
		if err != nil || isText {
			return fmt.Errorf("%s : nombre entier attendu (sans guillemets)", key)
		}
		*p = v
		return nil
	}
	return fmt.Errorf("clé inconnue %q", key)
}

// Check vérifie que la configuration est complète et cohérente.
func (c Config) Check() error {
	missing := []string{}
	for _, f := range []struct{ name, val string }{
		{"url", c.URL}, {"node", c.Node}, {"pool", c.Pool}, {"iso_storage", c.ISOStorage},
		{"token_id", c.TokenID}, {"token_secret", c.TokenSecret}, {"wan_bridge", c.WANBridge},
	} {
		if f.val == "" {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("configuration Proxmox incomplète, à renseigner : %s", strings.Join(missing, ", "))
	}
	if !strings.HasPrefix(c.URL, "https://") {
		return fmt.Errorf("url doit commencer par https:// (exemple : https://192.0.2.10:8006)")
	}
	if !strings.Contains(c.TokenID, "!") {
		return fmt.Errorf("token_id de la forme utilisateur@royaume!nom attendu (exemple : vmfactory@pve!lanceur)")
	}
	if c.VMIDMin < 100 || c.VMIDMax < c.VMIDMin {
		return fmt.Errorf("plage vmid_min..vmid_max invalide (%d..%d) : exemple 8000..8999", c.VMIDMin, c.VMIDMax)
	}
	return nil
}

// ValidPoolName : nom de pool tel que Proxmox l'accepte (lettres, chiffres, - et _).
func ValidPoolName(p string) bool {
	if p == "" || len(p) > 64 {
		return false
	}
	for _, r := range p {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
