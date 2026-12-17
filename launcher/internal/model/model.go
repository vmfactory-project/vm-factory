// Package model décrit les données échangées entre le serveur (catalog.json)
// et le lanceur, ainsi que le plan de VM choisi par l'utilisateur.
package model

// ---------- Catalogue publié par le serveur ----------

type Catalog struct {
	Schema    int        `json:"schema"`
	Generated string     `json:"generated"`
	Templates []Template `json:"templates"`
	Features  []Feature  `json:"features"`
	Network   NetPlan    `json:"network"`           // plan d'adressage par défaut derrière pfSense
	Account   Account    `json:"account"`           // compte proposé par défaut dans les VM Linux
	Scripts   []Script   `json:"scripts,omitempty"` // ajouts de logiciels installables dans une VM existante
	Launcher  struct {
		Version string `json:"version"` // dernier lanceur publié sur le serveur (AAAAMMJJ.HHMM)
	} `json:"launcher"`
}

// Script : ajout de logiciel (dossier scripts/<id>/ du serveur), installé à la demande dans une VM déjà créée ou
// adoptée, par les outils invités de l'hyperviseur.
type Script struct {
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	Description   string                `json:"description"`
	NameEN        string                `json:"name_en,omitempty"`
	DescriptionEN string                `json:"description_en,omitempty"`
	Version       string                `json:"version"`
	AppliesTo     []string              `json:"applies_to"`
	Families      []string              `json:"families,omitempty"` // familles Linux prises en charge (vide = debian)
	Files         map[string]ScriptFile `json:"files"`              // os -> fichier
	Conflicts     []string              `json:"conflicts,omitempty"`
	Kinds         []string              `json:"kinds,omitempty"`
	Duration      string                `json:"duration,omitempty"`
	Message       string                `json:"message,omitempty"` // affiché après une installation réussie ({ip})
	MessageEN     string                `json:"message_en,omitempty"`
	Params        []FeatureParam        `json:"params"`
}

type ScriptFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Account : utilisateur et mot de passe proposés par défaut (section [account] de vmfactory.toml).
type Account struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

// LocalAccount : compte que le lanceur propose pour les VM créées sur ce PC, quelle que soit la source des images.
// Le compte publié par un serveur d'images (section [account]) est celui de son propre réseau : il n'est pas repris
// pour les VM locales. L'utilisateur peut toujours choisir un autre compte dans le lanceur.
var LocalAccount = Account{User: "user", Password: "P@ssw0rd"}

type Disk struct {
	File        string `json:"file"` // chemin relatif sur le serveur
	SizeBytes   int64  `json:"size_bytes"`
	VirtualSize int64  `json:"virtual_size_bytes"`
	SHA256      string `json:"sha256"`
}

type Hardware struct {
	CPUs        int    `json:"cpus"`
	MemoryMB    int    `json:"memory_mb"`
	Firmware    string `json:"firmware"`  // "bios" (tous les templates actuels)
	DiskBus     string `json:"disk_bus"`  // "sata"
	NICModel    string `json:"nic_model"` // "e1000"
	Graphics    string `json:"graphics"`  // "vga" ou "vmsvga"
	VBoxOSType  string `json:"vbox_ostype"`
	VMwareGuest string `json:"vmware_guestos"`
	MaxNICs     int    `json:"max_nics"`
}

type Template struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	OS          string `json:"os"`             // linux | windows | freebsd
	Role        string `json:"role"`           // endpoint | router
	Kind        string `json:"kind,omitempty"` // server | client | "" (genre de machine : limite les fonctionnalités proposées)
	// Family : famille d'un modèle Linux (« debian », « ubuntu », « redhat »…). Vide = « debian » (images d'origine).
	// Les fonctionnalités et les logiciels de la partie 4 indiquent les familles pour lesquelles ils sont écrits.
	Family   string   `json:"family,omitempty"`
	Version  string   `json:"version"`
	Disk     Disk     `json:"disk"`
	HW       Hardware `json:"hw"`
	User     string   `json:"user"`
	Password string   `json:"password"`
	Notes    string   `json:"notes,omitempty"`
	// Agent : version de l'agent installé dans l'image (pfSense : 2 = accepte des modifications ponctuelles
	// après sa création, ex. le relais DHCP). Figé à la publication de l'image (meta.json).
	Agent int `json:"agent,omitempty"`
	// Textes en anglais (interface en anglais), facultatifs
	NameEN        string `json:"name_en,omitempty"`
	DescriptionEN string `json:"description_en,omitempty"`
	NotesEN       string `json:"notes_en,omitempty"`
}

type FeatureParam struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	LabelEN string `json:"label_en,omitempty"`
	Default string `json:"default"`
	// Required : la valeur doit être saisie (pas de valeur par défaut possible, ex. adresse du serveur GLPI)
	Required bool `json:"required,omitempty"`
}

type Feature struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	NameEN        string            `json:"name_en,omitempty"`
	DescriptionEN string            `json:"description_en,omitempty"`
	AppliesTo     []string          `json:"applies_to"`            // OS compatibles
	Families      []string          `json:"families,omitempty"`    // familles Linux prises en charge (vide = debian)
	Kinds         []string          `json:"kinds,omitempty"`       // genres de machine autorisés (vide = tous), ex. ["server"]
	Auto          bool              `json:"auto,omitempty"`        // ajoutée d'office à chaque VM du bon système (ex. outils invités), cachée dans l'interface
	AnyNetwork    bool              `json:"any_network,omitempty"` // ne demande pas d'IP statique (fonctionne aussi en NAT / DHCP)
	Params        []FeatureParam    `json:"params"`
	Scripts       map[string]string `json:"scripts"`             // os -> chemin relatif sur le serveur
	Conflicts     []string          `json:"conflicts,omitempty"` // fonctionnalités incompatibles sur la même VM
}

// Subnet : un des réseaux derrière pfSense.
type Subnet struct {
	Name    string `json:"name"`            // lan_client, lan_server, lan_dmz
	CIDR    string `json:"cidr"`            // 10.10.20.0/24
	Gateway string `json:"gateway"`         // IP de pfSense sur ce réseau
	Relay   string `json:"relay,omitempty"` // relais DHCP : les demandes DHCP de ce réseau sont transmises à ce serveur (IP)
	// Serveur DHCP de pfSense sur ce réseau : plage d'adresses distribuées (vide = désactivé)
	DHCPFrom string `json:"dhcp_from,omitempty"`
	DHCPTo   string `json:"dhcp_to,omitempty"`
}

type NetPlan struct {
	DNS     string   `json:"dns"` // DNS donné aux VM (par défaut : l'IP de pfSense du réseau)
	Subnets []Subnet `json:"subnets"`
	// Serveurs DNS de pfSense (Système > Configuration générale) : pfSense leur transmet les requêtes des VM.
	// Vide = pfSense interroge lui-même les serveurs racines (et les DNS reçus sur le WAN).
	PfSenseDNS []string `json:"pfsense_dns,omitempty"`
}

// ---------- Plan de laboratoire (choix de l'utilisateur) ----------

// VMRequest : une VM demandée par l'utilisateur.
type VMRequest struct {
	Name     string            `json:"name"`      // nom d'hôte
	Template string            `json:"template"`  // id du template
	Subnet   string            `json:"subnet"`    // lan_client | lan_server | lan_dmz | "" (NAT simple)
	IP       string            `json:"ip"`        // vide = automatique
	DHCP     bool              `json:"dhcp"`      // derrière pfSense : adresse obtenue par DHCP (pas d'IP statique)
	Bridged  bool              `json:"bridged"`   // hors pfSense : pont sur la carte réseau du PC (au lieu du NAT)
	CPUs     int               `json:"cpus"`      // 0 = valeur du template
	MemoryMB int               `json:"memory_mb"` // 0 = valeur du template
	DiskGB   int               `json:"disk_gb"`   // 0 = taille du template ; sinon agrandi (jamais réduit)
	Features []string          `json:"features"`
	Params   map[string]string `json:"params"`             // "<feature>.<clé>" -> valeur
	User     string            `json:"user,omitempty"`     // VM Linux : compte à créer (vide = compte par défaut du catalogue)
	Password string            `json:"password,omitempty"` // VM Linux : son mot de passe (vide = celui par défaut). Jamais enregistré.
	Scripts  map[string]string `json:"scripts,omitempty"`  // logiciels ajoutés après la création : id -> version installée
}

type LabRequest struct {
	Name       string      `json:"name"`
	Hypervisor string      `json:"hypervisor"` // virtualbox | vmware
	Subnets    []Subnet    `json:"subnets"`    // surcharge éventuelle du plan par défaut
	VMs        []VMRequest `json:"vms"`
	AdminPass  string      `json:"admin_password"` // mot de passe commun (vide = valeur du template)

	// Ajout de VM à un environnement existant (version 2) : VM déjà présentes, dont le nom et l'IP sont réservés
	Reserved     []Reservation `json:"reserved,omitempty"`
	RouterExists bool          `json:"router_exists,omitempty"` // un pfSense est déjà installé
	// ShortNets : réseaux internes nommés « vmfactory-lan_server » (lisible) au lieu de « vmf-0c6974-lan_server ».
	// Fixé à la création de l'environnement : un environnement existant garde ses anciens noms (sinon ses nouvelles
	// VM ne seraient plus sur le même réseau que son pfSense).
	ShortNets bool `json:"short_nets,omitempty"`
}

// Reservation : une VM déjà créée (son nom et son adresse ne peuvent pas être réutilisés).
type Reservation struct {
	Name   string `json:"name"`
	Subnet string `json:"subnet"`
	IP     string `json:"ip"`
}

// FamilyOf : famille d'un modèle Linux (vide = « debian », celle des images d'origine).
func FamilyOf(t Template) string {
	if t.Family == "" {
		return "debian"
	}
	return t.Family
}

// FamilyOK : un script Linux écrit pour families convient-il au modèle t ? Les autres systèmes (Windows,
// pfSense) ne sont pas concernés. Liste vide = écrit pour Debian (fonctionnalités et logiciels d'origine).
func FamilyOK(families []string, t Template) bool {
	if t.OS != "linux" {
		return true
	}
	if len(families) == 0 {
		families = []string{"debian"}
	}
	for _, f := range families {
		if f == FamilyOf(t) {
			return true
		}
	}
	return false
}
