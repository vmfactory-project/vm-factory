package pve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
)

// Snap : instantané d'une VM, tel que Proxmox le liste (sans l'entrée « current », l'état présent).
type Snap struct {
	Name        string `json:"nom"`
	Description string `json:"description"`
	Time        int64  `json:"date"`   // secondes depuis 1970 (0 si inconnue)
	Parent      string `json:"parent"` // instantané précédent
	RAM         bool   `json:"memoire"`
}

// Nom d'instantané accepté par Proxmox : une lettre en tête, puis lettres, chiffres, « - » ou « _ », 40 au plus.
var snapNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{1,39}$`)

// CheckSnapName : message clair plutôt que l'erreur brute de Proxmox.
func CheckSnapName(name string) error {
	if !snapNameRe.MatchString(name) {
		return fmt.Errorf("nom d'instantané « %s » refusé : une lettre en tête, puis lettres, chiffres, - ou _ (2 à 40 caractères, sans espace ni accent)", name)
	}
	return nil
}

// Snapshots : instantanés d'une VM de VM Factory, du plus ancien au plus récent.
func (c *Client) Snapshots(vmid int) ([]Snap, error) {
	if _, err := c.owned(vmid); err != nil {
		return nil, err
	}
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/snapshot", nil)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Time        int64  `json:"snaptime"`
		Parent      string `json:"parent"`
		VMState     int    `json:"vmstate"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("liste des instantanés illisible : %w", err)
	}
	out := []Snap{}
	for _, r := range raw {
		if r.Name == "current" {
			continue
		}
		out = append(out, Snap{Name: r.Name, Description: r.Description, Time: r.Time, Parent: r.Parent, RAM: r.VMState == 1})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// CreateSnapshot : instantané du disque (sans la mémoire : rapide, et la VM repart éteinte si on y revient).
func (c *Client) CreateSnapshot(vmid int, name, description string) error {
	if err := CheckSnapName(name); err != nil {
		return err
	}
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	return c.do(http.MethodPost, c.qemu(vmid)+"/snapshot", url.Values{"snapname": {name}, "description": {description}}, shortTimeout)
}

// RollbackSnapshot : remet la VM dans l'état de l'instantané (l'état présent est perdu).
func (c *Client) RollbackSnapshot(vmid int, name string) error {
	if err := CheckSnapName(name); err != nil {
		return err
	}
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	return c.do(http.MethodPost, c.qemu(vmid)+"/snapshot/"+url.PathEscape(name)+"/rollback", nil, shortTimeout)
}

// DeleteSnapshot : supprime un instantané (la VM elle-même ne change pas).
func (c *Client) DeleteSnapshot(vmid int, name string) error {
	if err := CheckSnapName(name); err != nil {
		return err
	}
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	return c.do(http.MethodDelete, c.qemu(vmid)+"/snapshot/"+url.PathEscape(name), nil, shortTimeout)
}
