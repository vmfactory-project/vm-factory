package pve

// Mise à jour des VM de VM Factory (étape 2d.4) par l'agent invité QEMU.
//
// Lancer une commande dans une VM (agent/exec) exige le droit VM.GuestAgent.Unrestricted, qui revient à être root
// DANS la VM. Ce droit n'est donc donné qu'à un jeton à part (compte vmfactory-maj@pve, rôle VMFactoryUpdate,
// sur le seul pool de VM Factory, avec une date d'expiration) : tools/proxmox/preparer-vmfactory.sh --maj.
//
// Le navigateur ne choisit jamais la commande : il demande « vérifier » ou « mettre à jour » une VM, et seules les
// deux commandes FIXES ci-dessous peuvent être lancées. Le garde-fou habituel s'applique (pool ET plage réservée).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MajConfig : la même configuration, avec le jeton de mise à jour à la place du jeton principal.
func (c Config) MajConfig() (Config, bool) {
	if c.MajTokenID == "" || c.MajTokenSecret == "" {
		return c, false
	}
	m := c
	m.TokenID, m.TokenSecret = c.MajTokenID, c.MajTokenSecret
	return m, true
}

// Commandes lancées dans la VM. Les lignes « VMF-… » sont lues par VM Factory ; le reste est le journal d'apt.
// --with-new-pkgs : comme « apt upgrade », installe aussi un nouveau noyau, sans jamais rien désinstaller.
// DPkg::Lock::Timeout : attend (5 min au plus) qu'une autre installation en cours dans la VM se termine.
const (
	checkScript = `# VMF-VERIFIER
export DEBIAN_FRONTEND=noninteractive LC_ALL=C
command -v apt-get >/dev/null 2>&1 || { echo VMF-SANS-APT; exit 3; }
apt-get update -q >/dev/null 2>&1 || echo VMF-ECHEC-UPDATE
apt-get -s -o Debug::NoLocking=1 --with-new-pkgs upgrade 2>/dev/null | awk '/^Inst /{print "VMF-PAQUET " $2}'
[ -f /var/run/reboot-required ] && echo VMF-REDEMARRER
exit 0`
	upgradeScript = `# VMF-METTRE-A-JOUR
export DEBIAN_FRONTEND=noninteractive LC_ALL=C
command -v apt-get >/dev/null 2>&1 || { echo VMF-SANS-APT; exit 3; }
apt-get -q -o DPkg::Lock::Timeout=300 update || exit 10
apt-get -y -q -o DPkg::Lock::Timeout=300 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --with-new-pkgs upgrade
rc=$?
[ -f /var/run/reboot-required ] && echo VMF-REDEMARRER
exit $rc`
)

// Durées maximales : vérification (apt-get update) et mise à jour complète.
const (
	checkTimeout   = 5 * time.Minute
	upgradeTimeout = 40 * time.Minute
)

// UpdateInfo : état des mises à jour d'une VM, tel que vu à la dernière vérification.
type UpdateInfo struct {
	VMID     int       `json:"vmid"`
	Packages []string  `json:"paquets"`    // paquets à mettre à jour
	Reboot   bool      `json:"redemarrer"` // /var/run/reboot-required existe dans la VM
	System   string    `json:"systeme"`    // ex. « Debian GNU/Linux 13 (trixie) »
	NoApt    bool      `json:"sans_apt"`   // pas de apt-get dans la VM (pfSense, Windows…)
	Warning  string    `json:"avertissement,omitempty"`
	Checked  time.Time `json:"-"`
	Log      string    `json:"journal,omitempty"` // fin du journal de la dernière mise à jour
}

// AgentPing : l'agent invité répond-il ? (VM allumée et qemu-guest-agent lancé)
func (c *Client) AgentPing(vmid int) error {
	_, err := c.call(http.MethodPost, c.qemu(vmid)+"/agent/ping", nil)
	return err
}

// AgentOS : nom du système de la VM, donné par l'agent invité.
func (c *Client) AgentOS(vmid int) (id, pretty string, err error) {
	data, err := c.call(http.MethodGet, c.qemu(vmid)+"/agent/get-osinfo", nil)
	if err != nil {
		return "", "", err
	}
	var out struct {
		Result struct {
			ID     string `json:"id"`
			Pretty string `json:"pretty-name"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", "", err
	}
	return out.Result.ID, out.Result.Pretty, nil
}

// agentRun lance un script FIXE de ce fichier dans la VM et attend sa fin. Renvoie le code de sortie et la sortie.
func (c *Client) agentRun(vmid int, script string, timeout time.Duration) (int, string, error) {
	data, err := c.call(http.MethodPost, c.qemu(vmid)+"/agent/exec",
		url.Values{"command": {"/bin/sh", "-c", script}})
	if err != nil {
		return 0, "", err
	}
	var started struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal(data, &started); err != nil || started.PID == 0 {
		return 0, "", fmt.Errorf("l'agent invité n'a pas lancé la commande")
	}
	end := time.Now().Add(timeout)
	for {
		data, err := c.call(http.MethodGet, c.qemu(vmid)+"/agent/exec-status", url.Values{"pid": {strconv.Itoa(started.PID)}})
		if err != nil {
			return 0, "", err
		}
		var st struct {
			Exited   int    `json:"exited"`
			ExitCode int    `json:"exitcode"`
			Out      string `json:"out-data"`
			Err      string `json:"err-data"`
		}
		if err := json.Unmarshal(data, &st); err != nil {
			return 0, "", fmt.Errorf("réponse de l'agent illisible : %w", err)
		}
		if st.Exited == 1 {
			return st.ExitCode, st.Out + st.Err, nil
		}
		if time.Now().After(end) {
			return 0, "", fmt.Errorf("toujours en cours dans la VM après %s : vérifiez dans sa console", timeout)
		}
		time.Sleep(c.Wait)
	}
}

// checkAgent : garde-fou puis vérification que l'agent répond et que le système a apt.
func (c *Client) checkAgent(vmid int, info *UpdateInfo) error {
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	if err := c.AgentPing(vmid); err != nil {
		return fmt.Errorf("l'agent invité ne répond pas (VM éteinte, en cours de démarrage, ou qemu-guest-agent absent) : %w", err)
	}
	if _, pretty, err := c.AgentOS(vmid); err == nil {
		info.System = pretty
	}
	return nil
}

// CheckUpdates : liste des mises à jour en attente dans une VM allumée (rien n'est installé).
func (c *Client) CheckUpdates(vmid int) (UpdateInfo, error) {
	info := UpdateInfo{VMID: vmid, Packages: []string{}, Checked: time.Now()}
	if err := c.checkAgent(vmid, &info); err != nil {
		return info, err
	}
	code, out, err := c.agentRun(vmid, checkScript, checkTimeout)
	if err != nil {
		return info, err
	}
	parseMarkers(out, &info)
	if code != 0 && !info.NoApt {
		return info, fmt.Errorf("vérification en échec dans la VM (code %d)", code)
	}
	return info, nil
}

// Upgrade installe les mises à jour d'une VM allumée. snapshot : nom de l'instantané à créer avant (ou vide).
func (c *Client) Upgrade(vmid int, snapshot string, step func(string)) (UpdateInfo, error) {
	info := UpdateInfo{VMID: vmid, Packages: []string{}, Checked: time.Now()}
	if err := c.checkAgent(vmid, &info); err != nil {
		return info, err
	}
	if snapshot != "" {
		step("instantané « " + snapshot + " »")
		if err := c.do(http.MethodPost, c.qemu(vmid)+"/snapshot", url.Values{"snapname": {snapshot},
			"description": {"Avant la mise à jour lancée depuis VM Factory"}}, shortTimeout); err != nil {
			return info, fmt.Errorf("instantané impossible, mise à jour annulée : %w", err)
		}
	}
	step("apt-get update puis upgrade dans la VM (plusieurs minutes)")
	code, out, err := c.agentRun(vmid, upgradeScript, upgradeTimeout)
	info.Log = tail(out, 15)
	if err != nil {
		return info, err
	}
	parseMarkers(out, &info)
	if info.NoApt {
		return info, fmt.Errorf("pas d'apt-get dans cette VM : mise à jour impossible par VM Factory")
	}
	if code == 10 {
		return info, fmt.Errorf("apt-get update en échec (dépôts injoignables ?) : rien n'a été installé")
	}
	if code != 0 {
		return info, fmt.Errorf("apt-get upgrade en échec (code %d) : voir le journal", code)
	}
	return info, nil
}

// SnapshotName : nom d'instantané autorisé par Proxmox (lettre en tête, 40 caractères au plus).
func SnapshotName(t time.Time) string { return "vmf-avant-maj-" + t.Format("20060102-1504") }

func parseMarkers(out string, info *UpdateInfo) {
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "VMF-PAQUET "):
			info.Packages = append(info.Packages, strings.TrimPrefix(l, "VMF-PAQUET "))
		case l == "VMF-REDEMARRER":
			info.Reboot = true
		case l == "VMF-SANS-APT":
			info.NoApt = true
		case l == "VMF-ECHEC-UPDATE":
			info.Warning = "apt-get update a échoué : la liste peut être incomplète (dépôts injoignables ?)"
		}
	}
}

// tail : dernières lignes d'un journal, sans les lignes vides ni les marqueurs.
func tail(s string, n int) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, "\r "); l != "" && !strings.HasPrefix(l, "VMF-") {
			keep = append(keep, l)
		}
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, "\n")
}
