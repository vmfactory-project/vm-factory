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
	"errors"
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

// Commandes lancées dans la VM. Les lignes « VMF-… » sont lues par VM Factory ; le reste est le journal d'apt ou de dnf.
// ASCII SEULEMENT dans ces scripts (test TestAgentScriptsASCII) : un caractère accentué dans une commande de
// l'agent invité a bloqué le canal entre Proxmox VE 9.2 et l'agent (17/12 : « got timeout », puis agent perdu
// jusqu'au redémarrage de la VM).
// --with-new-pkgs : comme « apt upgrade », installe aussi un nouveau noyau, sans jamais rien désinstaller.
// DPkg::Lock::Timeout : attend (5 min au plus) qu'une autre installation en cours dans la VM se termine.
const (
	// dnfReboot : AlmaLinux, Rocky, Fedora : un redemarrage est-il necessaire ? (code 1 = oui, si la commande existe)
	dnfReboot = `  if dnf needs-restarting --help >/dev/null 2>&1; then
    dnf -q needs-restarting -r >/dev/null 2>&1
    [ $? -eq 1 ] && echo VMF-REDEMARRER
  fi`
	checkScript = `# VMF-VERIFIER
export DEBIAN_FRONTEND=noninteractive LC_ALL=C
# apt-get update returns 0 even when no repository answers: its warnings are read instead
VMF_DEPOTS='^(W|E): (Failed to fetch|Some index files failed|Unable to fetch)|Temporary failure resolving|Could not resolve|Could not connect|Network is unreachable|No route to host|Connection timed out'
if ! command -v apt-get >/dev/null 2>&1; then
  command -v dnf >/dev/null 2>&1 || { echo VMF-SANS-APT; exit 3; }
  out=$(dnf -q --refresh check-update 2>/dev/null); rc=$?
  # 100 = updates available, 0 = none, anything else = repositories unreachable
  [ $rc -eq 0 ] || [ $rc -eq 100 ] || echo VMF-ECHEC-UPDATE
  [ $rc -eq 100 ] && printf '%s\n' "$out" | awk '/^Obsoleting/{exit} NF==3 && $1 ~ /\.(x86_64|noarch|i686|aarch64)$/{print "VMF-PAQUET " $1}'
` + dnfReboot + `
  exit 0
fi
out=$(apt-get update -q 2>&1) && ! printf '%s\n' "$out" | grep -qE "$VMF_DEPOTS" || echo VMF-ECHEC-UPDATE
apt-get -s -o Debug::NoLocking=1 --with-new-pkgs upgrade 2>/dev/null | awk '/^Inst /{print "VMF-PAQUET " $2}'
[ -f /var/run/reboot-required ] && echo VMF-REDEMARRER
exit 0`
	upgradeScript = `# VMF-METTRE-A-JOUR
export DEBIAN_FRONTEND=noninteractive LC_ALL=C
# apt-get update returns 0 even when no repository answers: its warnings are read instead
VMF_DEPOTS='^(W|E): (Failed to fetch|Some index files failed|Unable to fetch)|Temporary failure resolving|Could not resolve|Could not connect|Network is unreachable|No route to host|Connection timed out'
if ! command -v apt-get >/dev/null 2>&1; then
  command -v dnf >/dev/null 2>&1 || { echo VMF-SANS-APT; exit 3; }
  dnf -q --refresh makecache 2>&1 || exit 10
  dnf -y upgrade
  rc=$?
` + dnfReboot + `
  exit $rc
fi
out=$(apt-get -q -o DPkg::Lock::Timeout=300 update 2>&1); rc=$?
printf '%s\n' "$out"
[ $rc -eq 0 ] && ! printf '%s\n' "$out" | grep -qE "$VMF_DEPOTS" || exit 10
apt-get -y -q -o DPkg::Lock::Timeout=300 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --with-new-pkgs upgrade
rc=$?
[ -f /var/run/reboot-required ] && echo VMF-REDEMARRER
exit $rc`
)

// La mise à jour tourne DÉTACHÉE de l'agent invité : quand apt met à jour qemu-guest-agent lui-même, l'agent
// redémarre et arrêtait avec lui l'apt qu'il avait lancé (constaté le 17/12 : dpkg interrompu au milieu). Elle est
// donc lancée comme un service à part (systemd-run, sinon setsid), avec son journal et son code de sortie dans
// MajDir ; VM Factory relit ces fichiers, et attend simplement que l'agent revienne s'il redémarre entre-temps.
const MajDir = "/var/lib/vmfactory-maj"

// startUpgradeScript : écrit le script de mise à jour dans la VM et le lance comme service détaché (unit : nom unique).
func startUpgradeScript(unit string) string {
	return `# VMF-LANCER-MAJ
command -v apt-get >/dev/null 2>&1 || command -v dnf >/dev/null 2>&1 || { echo VMF-SANS-APT; exit 3; }
d=` + MajDir + `
mkdir -p "$d" && rm -f "$d/fin" "$d/journal" || exit 4
cat > "$d/maj.sh" <<'VMF_FIN_DU_SCRIPT'
` + upgradeScript + `
VMF_FIN_DU_SCRIPT
run="sh $d/maj.sh > $d/journal 2>&1; echo \$? > $d/fin"
if command -v systemd-run >/dev/null 2>&1 && systemd-run --unit=` + unit + ` --collect --quiet /bin/sh -c "$run" 2>/dev/null; then
  :
else
  setsid nohup /bin/sh -c "$run" >/dev/null 2>&1 </dev/null &
fi
echo VMF-LANCE`
}

// statusScript : fin de la mise à jour détachée ? « VMF-FIN <code> » puis la fin du journal, sinon « VMF-EN-COURS ».
const statusScript = `# VMF-ETAT-MAJ
d=` + MajDir + `
if [ -f "$d/fin" ]; then echo "VMF-FIN $(cat "$d/fin")"; tail -n 200 "$d/journal"; else echo VMF-EN-COURS; fi`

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
	NoApt    bool      `json:"sans_apt"`   // ni apt ni dnf dans la VM (pfSense, Windows…)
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
	// Une seule demande : la renvoyer pourrait lancer le script deux fois et encombrer le canal de l'agent.
	if err := c.agentReady(vmid); err != nil {
		return 0, "", err
	}
	data, err := c.call(http.MethodPost, c.qemu(vmid)+"/agent/exec", url.Values{"command": {"/bin/sh", "-c", script}})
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

// ApplyNetwork : fait relire à NetworkManager le profil « lab » écrit par l'agent VM Factory et l'active, sans
// redémarrer la VM. Exige le droit de lancer une commande (VM.GuestAgent.Unrestricted), comme les mises à jour.
func (c *Client) ApplyNetwork(vmid int) error {
	code, out, err := c.agentRun(vmid, "nmcli connection reload && nmcli --wait 15 connection up lab", 30*time.Second)
	if err == nil && code != 0 {
		err = fmt.Errorf("nmcli (%d) : %s", code, strings.TrimSpace(out))
	}
	return err
}

// ErrAgentOption : sans cette option, Proxmox ne transmet rien à l'agent invité, même installé.
var ErrAgentOption = errors.New("l'agent invité n'est pas en place : l'option « Agent QEMU » est désactivée dans Proxmox pour cette VM")

// AgentSettle : durée pendant laquelle on attend qu'un agent pas encore prêt réponde au « ping ».
var AgentSettle = 3 * time.Minute

// agentReady attend (AgentSettle au plus) que l'agent invité réponde au « ping », sans rien lancer d'autre.
func (c *Client) agentReady(vmid int) error {
	until := time.Now().Add(AgentSettle)
	for {
		err := c.AgentPing(vmid)
		if err == nil || !agentBusy(err) || time.Now().After(until) {
			if err != nil {
				return fmt.Errorf("Proxmox ne reçoit pas de réponse de l'agent invité de la VM %d (son onglet Résumé l'indique aussi) : %w", vmid, err)
			}
			return nil
		}
		time.Sleep(5 * c.Wait)
	}
}

// agentBusy : l'agent invité n'a pas (encore) répondu à temps — erreur passagère, à réessayer.
func agentBusy(err error) bool {
	m := err.Error()
	return strings.Contains(m, "got timeout") || strings.Contains(m, "QEMU guest agent is not running")
}

// checkAgent : garde-fou puis vérification que l'agent répond.
func (c *Client) checkAgent(vmid int, info *UpdateInfo) error {
	if _, err := c.owned(vmid); err != nil {
		return err
	}
	if err := c.AgentPing(vmid); err != nil {
		switch AgentWhy(err) { // cas connus : message clair, sans l'appel brut à Proxmox
		case AgentOption:
			return ErrAgentOption
		case AgentMute:
			return errors.New("l'agent invité ne répond pas : qemu-guest-agent est absent ou arrêté dans la VM, ou elle démarre encore")
		}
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
	step("installation des mises à jour dans la VM (plusieurs minutes)")
	code, out, err := c.upgradeDetached(vmid)
	info.Log = tail(out, 15)
	if err != nil {
		return info, err
	}
	parseMarkers(out, &info)
	if info.NoApt {
		return info, fmt.Errorf("ni apt ni dnf dans cette VM : mise à jour impossible par VM Factory")
	}
	if code == 10 {
		return info, fmt.Errorf("dépôts injoignables (VM sans accès Internet ?) : rien n'a été installé")
	}
	if code != 0 {
		return info, fmt.Errorf("mise à jour en échec (code %d) : voir le journal", code)
	}
	return info, nil
}

// upgradeDetached lance la mise à jour hors de l'agent invité puis attend sa fin en relisant son état. Une erreur de
// l'agent pendant l'attente (il redémarre parce qu'apt le met à jour) n'arrête rien : on réessaie.
func (c *Client) upgradeDetached(vmid int) (int, string, error) {
	unit := fmt.Sprintf("vmf-maj-%d", time.Now().UnixNano())
	code, out, err := c.agentRun(vmid, startUpgradeScript(unit), checkTimeout)
	if err != nil {
		return 0, "", err
	}
	if !strings.Contains(out, "VMF-LANCE") {
		if strings.Contains(out, "VMF-SANS-APT") {
			return code, out, nil
		}
		return 0, out, fmt.Errorf("mise à jour non lancée dans la VM (code %d)", code)
	}
	end := time.Now().Add(upgradeTimeout)
	var lastErr error
	for time.Now().Before(end) {
		time.Sleep(c.Wait)
		_, st, err := c.agentRun(vmid, statusScript, time.Minute)
		if err != nil { // agent en cours de redémarrage : la mise à jour, elle, continue
			lastErr = err
			continue
		}
		lines := strings.SplitN(st, "\n", 2)
		if first := strings.TrimSpace(lines[0]); strings.HasPrefix(first, "VMF-FIN ") {
			rc, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(first, "VMF-FIN ")))
			rest := ""
			if len(lines) > 1 {
				rest = lines[1]
			}
			return rc, rest, nil
		}
	}
	msg := fmt.Sprintf("toujours en cours dans la VM après %s : journal dans %s/journal (console de la VM)", upgradeTimeout, MajDir)
	if lastErr != nil {
		msg += " ; dernière erreur de l'agent : " + lastErr.Error()
	}
	return 0, "", errors.New(msg)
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
			info.Warning = "dépôts injoignables (VM sans accès Internet ?) : la liste des mises à jour n'a pas pu être relue"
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
