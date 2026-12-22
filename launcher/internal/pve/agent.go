package pve

// Agent invité QEMU d'une VM : détection (option de Proxmox, réponse dans la VM) et activation de l'option.
//
// L'agent se compose de deux parties : l'option « Agent QEMU » de la VM dans Proxmox, et le programme qemu-guest-agent
// installé DANS la VM. VM Factory peut activer l'option, mais pas installer le programme : sans agent, Proxmox n'offre
// aucun moyen de lancer une commande dans la VM.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Raisons pour lesquelles une VM allumée ne donne pas son adresse (AgentWhy).
const (
	AgentOption = "option" // option « Agent QEMU » désactivée dans Proxmox
	AgentMute   = "muet"   // option activée, mais rien ne répond dans la VM
)

// AgentWhy : raison d'une erreur de l'agent invité ("" : autre erreur, ou aucune).
func AgentWhy(err error) string {
	if err == nil {
		return ""
	}
	m := err.Error()
	switch {
	case strings.Contains(m, "No QEMU guest agent configured"):
		return AgentOption
	case strings.Contains(m, "QEMU guest agent is not running"):
		return AgentMute
	}
	return ""
}

// AgentState : état de l'agent invité d'une VM.
type AgentState struct {
	Option  bool   `json:"option"`  // option active dans la VM telle qu'elle tourne
	Pending bool   `json:"attente"` // option activée, prise en compte au prochain démarrage complet
	Running bool   `json:"allumee"` // VM allumée
	Replies bool   `json:"repond"`  // l'agent répond
	Windows bool   `json:"windows"` // type de système déclaré dans Proxmox
	raw     string // valeur actuelle de l'option
}

func agentOn(v string) bool {
	for _, f := range strings.Split(v, ",") {
		if f == "1" || f == "enabled=1" {
			return true
		}
	}
	return false
}

// AgentState lit l'option (réglages en attente compris) puis interroge l'agent.
func (c *Client) AgentState(vmid int) (AgentState, error) {
	var st AgentState
	g, err := c.owned(vmid)
	if err != nil {
		return st, err
	}
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/pending", nil)
	if err != nil {
		return st, err
	}
	var list []struct {
		Key     string      `json:"key"`
		Value   interface{} `json:"value"`
		Pending interface{} `json:"pending"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return st, fmt.Errorf("réglages de la VM %d illisibles : %w", vmid, err)
	}
	str := func(v interface{}) string {
		if v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
	for _, x := range list {
		switch x.Key {
		case "agent":
			st.raw = str(x.Value)
			st.Option = agentOn(st.raw)
			st.Pending = x.Pending != nil && agentOn(str(x.Pending)) && !st.Option
		case "ostype":
			st.Windows = strings.HasPrefix(str(x.Value), "w") // win10, win11, w2k22…
		}
	}
	st.Running = c.liveStatus(vmid, g.Status) == "running"
	st.Replies = st.Running && st.Option && c.AgentPing(vmid) == nil
	return st, nil
}

// EnableAgent active l'option « Agent QEMU » en gardant ses autres réglages. Prise en compte au démarrage suivant.
func (c *Client) EnableAgent(vmid int) error {
	st, err := c.AgentState(vmid)
	if err != nil || st.Option || st.Pending {
		return err
	}
	keep := []string{"1"}
	for _, f := range strings.Split(st.raw, ",") {
		if f != "" && f != "0" && !strings.HasPrefix(f, "enabled=") {
			keep = append(keep, f)
		}
	}
	return c.SetConfig(vmid, url.Values{"agent": {strings.Join(keep, ",")}})
}
