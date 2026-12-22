package deploy

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/isogen"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/plan"
)

// Modifications ponctuelles de pfSense après sa création (agent labinit.sh version 2) : le lanceur met sur le CD de
// configuration un script PHP qui change une seule partie de la configuration ; l'agent l'exécute une fois et répond
// sur le port série. Le reste de la configuration, y compris les réglages faits à la main, n'est pas touché.

// Délai d'attente de la réponse de l'agent (VM allumée : lecture du CD toutes les 20 s).
var patchWait = 2 * time.Minute

// PatchResult : résultat d'une modification.
type PatchResult struct {
	Applied bool   `json:"applied"` // appliquée et confirmée par pfSense
	Pending bool   `json:"pending"` // pfSense éteint : appliquée à son prochain démarrage
	Message string `json:"message"`
}

// SetRelay règle le relais DHCP de pfSense : relays associe un réseau à l'IP du serveur DHCP ("" = pas de relais).
func (e *Env) SetRelay(hypervisor string, relays map[string]string) (PatchResult, error) {
	addMu.Lock() // pas pendant une création de VM (même état, même CD)
	defer addMu.Unlock()
	st := e.loadEnv(hypervisor)
	if st.Router == "" {
		return PatchResult{}, fmt.Errorf("aucun pfSense dans cet environnement")
	}
	subnets := append([]model.Subnet(nil), st.Request.Subnets...)
	for i := range subnets {
		if ip, ok := relays[subnets[i].Name]; ok {
			subnets[i].Relay = strings.TrimSpace(ip)
		}
	}
	for _, n := range subnets {
		if n.DHCPFrom != "" {
			for _, m := range subnets {
				if m.Relay != "" {
					return PatchResult{}, fmt.Errorf("pfSense ne permet pas le relais DHCP et son serveur DHCP en même temps : désactivez d'abord le serveur DHCP de pfSense (%s)", n.Name)
				}
			}
		}
	}
	php, err := plan.RelayPatch(subnets)
	if err != nil {
		return PatchResult{}, err
	}
	desc := "relais DHCP"
	res, err := e.patchRouter(hypervisor, st, desc, php)
	if err != nil {
		return res, err
	}
	if err := e.updateState(EnvName(hypervisor), hypervisor, func(s *State) error {
		for i := range s.Request.Subnets {
			for _, n := range subnets {
				if n.Name == s.Request.Subnets[i].Name {
					s.Request.Subnets[i].Relay = n.Relay
				}
			}
		}
		return nil
	}); err != nil {
		return res, err
	}
	return res, nil
}

// DHCPRange : plage du serveur DHCP de pfSense sur un réseau (vide = désactivé).
type DHCPRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// SetDHCP active ou désactive le serveur DHCP de pfSense réseau par réseau (ranges : réseau -> plage, absente ou vide = désactivé).
func (e *Env) SetDHCP(hypervisor string, ranges map[string]DHCPRange) (PatchResult, error) {
	addMu.Lock()
	defer addMu.Unlock()
	st := e.loadEnv(hypervisor)
	if st.Router == "" {
		return PatchResult{}, fmt.Errorf("aucun pfSense dans cet environnement")
	}
	subnets := append([]model.Subnet(nil), st.Request.Subnets...)
	for i := range subnets {
		r := ranges[subnets[i].Name]
		subnets[i].DHCPFrom, subnets[i].DHCPTo = strings.TrimSpace(r.From), strings.TrimSpace(r.To)
	}
	php, err := plan.DHCPPatch(subnets)
	if err != nil {
		return PatchResult{}, err
	}
	res, err := e.patchRouter(hypervisor, st, "serveur DHCP de pfSense", php)
	if err != nil {
		return res, err
	}
	return res, e.updateState(EnvName(hypervisor), hypervisor, func(s *State) error {
		for i := range s.Request.Subnets {
			for _, n := range subnets {
				if n.Name == s.Request.Subnets[i].Name {
					s.Request.Subnets[i].DHCPFrom, s.Request.Subnets[i].DHCPTo = n.DHCPFrom, n.DHCPTo
				}
			}
		}
		return nil
	})
}

func (e *Env) routerSpec(st *State) (int, hv.VMSpec, bool) {
	for i, r := range st.Request.VMs {
		if strings.EqualFold(r.Name, st.Router) && i < len(st.Specs) {
			return i, st.Specs[i], true
		}
	}
	return 0, hv.VMSpec{}, false
}

// patchRouter écrit le CD de modification, le met dans le lecteur de pfSense et attend la réponse de l'agent.
func (e *Env) patchRouter(hypervisor string, st *State, desc string, php []byte) (PatchResult, error) {
	_, spec, ok := e.routerSpec(st)
	if !ok {
		return PatchResult{}, fmt.Errorf("pfSense introuvable dans l'état de l'environnement")
	}
	if spec.Agent < 2 || spec.SerialPath() == "" {
		return PatchResult{}, fmt.Errorf("ce pfSense a été créé avec une ancienne image, qui ne peut pas recevoir de modification : " +
			"réglez-le dans son interface web, ou supprimez-le et recréez-le")
	}
	drv, err := e.Driver(hypervisor)
	if err != nil {
		return PatchResult{}, err
	}
	cm, ok := drv.(hv.ConfigMedia)
	if !ok {
		return PatchResult{}, fmt.Errorf("modification impossible avec %s", drv.Name())
	}
	running := drv.State(spec) == hv.StateRunning
	if running && !cm.LiveMedia() {
		return PatchResult{}, fmt.Errorf("avec VMware, pfSense doit être éteint pour recevoir une modification : " +
			"dans sa console, choisissez « 6) Halt system », puis recommencez (elle sera appliquée à son démarrage)")
	}
	id := time.Now().UTC().Format("20060102T150405.000")
	env := fmt.Sprintf("VMF_PATCH_ID='%s'\nVMF_PATCH_DESC='%s'\n", id, strings.ReplaceAll(desc, "'", ""))
	iso := filepath.Join(filepath.Dir(spec.ConfigISO), spec.Name+"-patch-"+strings.NewReplacer(".", "", "T", "").Replace(id)+".iso")
	if err := os.WriteFile(iso, isogen.Build("LABCFG", []isogen.File{{Name: "patch.env", Data: []byte(env)}, {Name: "patch.php", Data: php}}), 0o644); err != nil {
		return PatchResult{}, err
	}
	e.logf("pfSense : envoi de la modification « %s »…", desc)
	if err := cm.SetConfigISO(spec, iso); err != nil {
		_ = os.Remove(iso)
		return PatchResult{}, err
	}
	old := spec.ConfigISO
	_ = e.updateState(EnvName(hypervisor), hypervisor, func(s *State) error {
		for i := range s.Specs {
			if s.Specs[i].Name == spec.Name {
				s.Specs[i].ConfigISO = iso
			}
		}
		return nil
	})
	if old != iso && strings.Contains(filepath.Base(old), "-patch-") {
		_ = os.Remove(old) // CD de la modification précédente (le CD de la création est gardé, au cas où)
	}
	if !running {
		return PatchResult{Pending: true, Message: "pfSense est éteint : la modification sera appliquée à son prochain démarrage"}, nil
	}
	ok, msg := waitPatch(spec.SerialPath(), id, patchWait)
	switch {
	case ok:
		e.logf("pfSense : %s", msg)
		return PatchResult{Applied: true, Message: msg}, nil
	case msg != "":
		return PatchResult{}, fmt.Errorf("pfSense a refusé la modification : %s", msg)
	default:
		return PatchResult{}, fmt.Errorf("pas de réponse de pfSense en %d minutes (agent ancien, ou pfSense bloqué au démarrage ?). "+
			"La modification sera appliquée à son prochain démarrage", int(patchWait.Minutes()))
	}
}

// waitPatch lit le fichier du port série jusqu'à la réponse « VMF|PATCH|<id>|OK|… » ou « …|FAIL|… ».
func waitPatch(path, id string, max time.Duration) (bool, string) {
	deadline := time.Now().Add(max)
	for {
		if f, err := os.Open(path); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if i := strings.Index(line, "VMF|PATCH|"+id+"|"); i >= 0 {
					f.Close()
					parts := strings.SplitN(line[i:], "|", 5)
					msg := ""
					if len(parts) == 5 {
						msg = parts[4]
					}
					ok := len(parts) >= 4 && parts[3] == "OK"
					if msg = strings.TrimSpace(msg); msg == "" {
						msg = map[bool]string{true: "modification appliquée", false: "échec sans message (voir /var/log/labinit.log dans pfSense)"}[ok]
					}
					return ok, msg
				}
			}
			f.Close()
		}
		if time.Now().After(deadline) {
			return false, ""
		}
		hv.Sleep(2 * time.Second)
	}
}
