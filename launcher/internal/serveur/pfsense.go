package serveur

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"vmfactory/launcher/internal/isogen"
	"vmfactory/launcher/internal/model"
	"vmfactory/launcher/internal/plan"
	"vmfactory/launcher/internal/pve"
)

// pfSense sur Proxmox : autant que l'on veut, chacun créé depuis un modèle préparé par preparer-pfsense.sh (agent
// invité QEMU + labinit.sh). Carte em0 = WAN (pont au choix, réseau de la box par défaut), em1… = cartes LAN, chacune
// sur un pont avec son réseau et son adresse. Sa configuration (config.xml + lab.env) arrive par un CD, ou par
// l'agent invité (fichiers « incoming.* » de /var/db/labinit) quand le jeton ne peut pas envoyer d'ISO ; labinit.sh
// l'installe puis redémarre pfSense.

// pfCDSize : taille de tous les CD présentés à un pfSense (configuration, modification, vide) ; voir isogen.BuildSized.
const pfCDSize = 1 << 20

// pfMaxLAN : cartes LAN au plus (Proxmox : net0 à net31 par VM, net0 = WAN).
const pfMaxLAN = 31

// PfStateDir : dossier de l'agent labinit.sh dans pfSense.
const PfStateDir = "/var/db/labinit"

// routerPlan : vérifie les cartes demandées pour un nouveau pfSense face aux pfSense existants, et donne
// l'adressage de ses réseaux pour plan.Resolve (passerelle = adresse de pfSense, plage DHCP éventuelle).
// Plusieurs pfSense peuvent partager un pont, avec le même réseau, des adresses différentes et un seul DHCP.
func routerPlan(cfg pve.Config, guests []pve.Guest, wan string, ifs []pve.PfIface) ([]model.Subnet, []pve.PfIface, error) {
	return checkPf(cfg, guests, wan, ifs, 0)
}

// checkPf : vérification des cartes d'un pfSense ; self = numéro du pfSense déjà créé que l'on modifie (ignoré
// parmi les « autres pfSense » du pont), 0 pour un nouveau. Chaque carte a au plus un serveur DHCP OU un relais
// DHCP, et pfSense n'accepte pas les deux à la fois sur des cartes différentes.
func checkPf(cfg pve.Config, guests []pve.Guest, wan string, ifs []pve.PfIface, self int) ([]model.Subnet, []pve.PfIface, error) {
	if !pve.ValidBridgeName(wan) {
		return nil, nil, fmt.Errorf("pont WAN invalide « %s »", wan)
	}
	if len(ifs) == 0 {
		return nil, nil, errors.New("ajoutez au moins une carte LAN à pfSense")
	}
	if len(ifs) > pfMaxLAN {
		return nil, nil, fmt.Errorf("%d cartes LAN au plus : Proxmox limite une VM à 32 cartes réseau (net0 à net31), dont le WAN", pfMaxLAN)
	}
	var out []model.Subnet
	var clean []pve.PfIface
	seen, used := map[string]bool{}, map[string]bool{"WAN": true}
	for i, f := range ifs {
		f.Bridge, f.CIDR, f.IP, f.DHCP = strings.TrimSpace(f.Bridge), strings.TrimSpace(f.CIDR), strings.TrimSpace(f.IP), strings.ReplaceAll(f.DHCP, " ", "")
		f.Relay = strings.TrimSpace(f.Relay)
		lbl := fmt.Sprintf("carte em%d (%s)", i+1, f.Bridge)
		switch {
		case !pve.ValidBridgeName(f.Bridge):
			return nil, nil, fmt.Errorf("carte em%d : pont invalide « %s »", i+1, f.Bridge)
		case f.Bridge == wan:
			return nil, nil, fmt.Errorf("%s : c'est aussi le pont du WAN", lbl)
		case seen[f.Bridge]:
			return nil, nil, fmt.Errorf("%s : pont déjà utilisé par une autre carte de ce pfSense", lbl)
		}
		seen[f.Bridge] = true
		if err := pve.CheckSubnet(f.CIDR, f.IP); err != nil {
			return nil, nil, fmt.Errorf("%s : %v", lbl, err)
		}
		if f.DHCP != "" && f.Relay != "" {
			return nil, nil, fmt.Errorf("%s : serveur DHCP ou relais DHCP, pas les deux", lbl)
		}
		if f.Relay != "" {
			a, err := netip.ParseAddr(f.Relay)
			if err != nil || !a.Is4() {
				return nil, nil, fmt.Errorf("%s : adresse du serveur DHCP à relayer invalide « %s »", lbl, f.Relay)
			}
			if inCIDR(f.Relay, f.CIDR) {
				return nil, nil, fmt.Errorf("%s : le serveur DHCP %s est sur ce même réseau, le relais est inutile", lbl, f.Relay)
			}
		}
		if other, ok := netOf(cfg, guests, f.Bridge); ok && othersThan(other.Routers, self) != nil {
			other.Routers = othersThan(other.Routers, self)
			if other.CIDR != f.CIDR {
				return nil, nil, fmt.Errorf("%s : ce pont porte déjà le réseau %s (pfSense %s) : même réseau obligatoire", lbl, other.CIDR, other.Routers[0].Name)
			}
			for _, r := range other.Routers {
				if r.IP == f.IP {
					return nil, nil, fmt.Errorf("%s : l'adresse %s est déjà celle de %s sur ce réseau", lbl, f.IP, r.Name)
				}
				if (r.DHCP != "" || r.Relay != "") && (f.DHCP != "" || f.Relay != "") {
					what := "serveur DHCP"
					if r.Relay != "" {
						what = "relais DHCP"
					}
					return nil, nil, fmt.Errorf("%s : %s a déjà un %s sur ce réseau : un seul serveur ou relais DHCP par réseau", lbl, r.Name, what)
				}
				if r.DHCP != "" && inRange(f.IP, r.DHCP) {
					return nil, nil, fmt.Errorf("%s : l'adresse %s est dans la plage DHCP de %s (%s)", lbl, f.IP, r.Name, r.DHCP)
				}
			}
		}
		sn := model.Subnet{Name: pfDescr(cfg.BridgeNames[f.Bridge], i, used), CIDR: f.CIDR, Gateway: f.IP}
		if f.DHCP != "" {
			from, to, ok := strings.Cut(f.DHCP, "-")
			if !ok || !inCIDR(from, f.CIDR) || !inCIDR(to, f.CIDR) {
				return nil, nil, fmt.Errorf("%s : plage DHCP invalide « %s » (début-fin, deux adresses du réseau %s)", lbl, f.DHCP, f.CIDR)
			}
			if other, ok := netOf(cfg, guests, f.Bridge); ok {
				for _, r := range othersThan(other.Routers, self) {
					if inRange(r.IP, f.DHCP) {
						return nil, nil, fmt.Errorf("%s : la plage DHCP contient l'adresse de %s (%s)", lbl, r.Name, r.IP)
					}
				}
			}
			sn.DHCPFrom, sn.DHCPTo = from, to
		}
		sn.Relay = f.Relay
		out = append(out, sn)
		clean = append(clean, f)
	}
	var dh, rl string
	for i, f := range clean {
		if f.DHCP != "" && dh == "" {
			dh = fmt.Sprintf("em%d", i+1)
		}
		if f.Relay != "" && rl == "" {
			rl = fmt.Sprintf("em%d", i+1)
		}
	}
	if dh != "" && rl != "" {
		return nil, nil, fmt.Errorf("pfSense n'accepte pas son serveur DHCP (%s) et le relais DHCP (%s) en même temps : choisissez l'un ou l'autre", dh, rl)
	}
	return out, clean, nil
}

// pfDescr : nom de l'interface dans pfSense (« descr » de config.xml) tiré du nom lisible du réseau : pfSense
// n'accepte que lettres, chiffres et « _ » (« Lan-Server » devient « Lan_Server », accents retirés), pas un nom
// fait seulement de chiffres, ni deux fois le même nom. Sans nom lisible : lan1, lan2… (LAN1, LAN2 dans pfSense).
func pfDescr(label string, i int, used map[string]bool) string {
	var b strings.Builder
	for _, r := range strings.NewReplacer("à", "a", "â", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i",
		"ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c", "ÿ", "y", "À", "A", "Â", "A", "É", "E", "È", "E", "Ê", "E",
		"Î", "I", "Ô", "O", "Ù", "U", "Û", "U", "Ç", "C", "œ", "oe", "Œ", "OE", "æ", "ae", "Æ", "AE").Replace(strings.TrimSpace(label)) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	name := strings.Trim(b.String(), "_")
	for strings.Contains(name, "__") {
		name = strings.ReplaceAll(name, "__", "_")
	}
	if len(name) > 24 {
		name = strings.TrimRight(name[:24], "_")
	}
	if name == "" {
		name = fmt.Sprintf("lan%d", i+1)
	} else if strings.Trim(name, "0123456789") == "" || pfReserved[strings.ToLower(name)] {
		name = "LAN_" + name // nom fait de chiffres, ou mot réservé de pf (règles du pare-feu invalides)
	}
	base := name
	for k := 2; used[strings.ToUpper(name)]; k++ {
		name = fmt.Sprintf("%s_%d", base, k)
	}
	used[strings.ToUpper(name)] = true
	return name
}

// pfReserved : mots réservés de pf, refusés comme nom d'interface par pfSense.
var pfReserved = map[string]bool{}

func init() {
	for _, w := range strings.Fields("all any antispoof anchor binat block bitmask divert-to drop from group in inet inet6 keep label " +
		"limit modulate nat no on out pass port proto queue quick rdr return route-to scrub set state synproxy table tag tagged to user " +
		"self urpf-failed") {
		pfReserved[w] = true
	}
}

// othersThan : les pfSense d'un réseau sauf celui que l'on modifie (nil s'il n'en reste aucun).
func othersThan(rs []routerOn, self int) []routerOn {
	var out []routerOn
	for _, r := range rs {
		if r.VMID != self {
			out = append(out, r)
		}
	}
	return out
}

// inRange : l'adresse est-elle dans la plage « début-fin » ?
func inRange(ip, rng string) bool {
	from, to, ok := strings.Cut(rng, "-")
	a, e1 := netip.ParseAddr(ip)
	f, e2 := netip.ParseAddr(from)
	t, e3 := netip.ParseAddr(to)
	return ok && e1 == nil && e2 == nil && e3 == nil && a.Compare(f) >= 0 && a.Compare(t) <= 0
}

var reDomainTag = regexp.MustCompile(`<domain>[^<]*</domain>`)

// labRouter : plan et configuration du pfSense (même code que VirtualBox et VMware : config.xml, lab.env).
func labRouter(r CreateRequest, subnets []model.Subnet) (*plan.VM, []byte, error) {
	cat := model.Catalog{
		Templates: []model.Template{{
			ID: "proxmox", Name: "pfSense (Proxmox)", OS: "freebsd", Role: "router",
			User: "admin", Password: "pfsense",
			HW: model.Hardware{CPUs: r.CPUs, MemoryMB: r.MemGB * 1024, NICModel: "e1000", MaxNICs: pfMaxLAN + 1},
		}},
		Network: model.NetPlan{Subnets: subnets},
	}
	req := model.LabRequest{
		Name: plan.EnvPrefix + "proxmox", Hypervisor: "proxmox", ShortNets: true, AdminPass: r.Password,
		VMs: []model.VMRequest{{Name: r.Name, Template: "proxmox"}},
	}
	lab, err := plan.Resolve(cat, req, nil)
	if err != nil {
		return nil, nil, err
	}
	v := lab.VMs[0]
	if x, ok := v.ConfigFiles["config.xml"]; ok && r.Domain != "" {
		v.ConfigFiles["config.xml"] = reDomainTag.ReplaceAll(x, []byte("<domain>"+r.Domain+"</domain>"))
	}
	names := make([]string, 0, len(v.ConfigFiles))
	for n := range v.ConfigFiles {
		names = append(names, n)
	}
	sort.Strings(names)
	var files []isogen.File
	for _, n := range names {
		files = append(files, isogen.File{Name: n, Data: v.ConfigFiles[n]})
	}
	return v, isogen.BuildSized("LABCFG", files, pfCDSize), nil
}

var reInstance = regexp.MustCompile(`(?m)^LAB_INSTANCE_ID='?([0-9a-f]+)'?`)

// createRouterJob : contrôles puis création du pfSense en arrière-plan.
func (j *Jobs) createRouterJob(p Proxmox, account string, r CreateRequest) (*Job, error) {
	c := p.Client
	cfg := c.Config()
	guests, err := c.Guests()
	if err != nil {
		return nil, err
	}
	if r.PfWAN == "" {
		r.PfWAN = cfg.WANBridge
	}
	subnets, ifs, err := routerPlan(cfg, guests, r.PfWAN, r.PfIfs)
	if err != nil {
		return nil, err
	}
	v, iso, err := labRouter(r, subnets)
	if err != nil {
		return nil, err
	}
	for _, g := range guests {
		if g.Name == v.DisplayName && g.Template != 1 { // un modèle peut porter le même nom
			return nil, fmt.Errorf("une VM %s existe déjà (%d) : choisissez un autre nom", g.Name, g.VMID)
		}
	}
	m := reInstance.FindSubmatch(v.ConfigFiles["lab.env"])
	if m == nil {
		return nil, errors.New("identifiant d'instance absent des réglages de pfSense")
	}
	pf := pve.PfSense{WAN: r.PfWAN, Ifaces: ifs}
	job, err := j.start(p.ID, account, "creer", v.DisplayName, 0)
	if err != nil {
		return nil, err
	}
	reply := j.copyOf(job)
	go func() {
		msg, vmid, err := j.createRouter(c, job, r, v, iso, string(m[1]), pf)
		if err == nil && r.onRouter != nil {
			r.onRouter(vmid, pf)
		}
		j.finish(job, err, msg)
	}()
	return reply, nil
}

func (j *Jobs) createRouter(c *pve.Client, job *Job, r CreateRequest, v *plan.VM, iso []byte, instance string, pf pve.PfSense) (string, int, error) {
	cfg := c.Config()
	step := func(s string) { j.update(job, func(x *Job) { x.Step = s }) }

	step("clonage du modèle")
	j.cloneMu.Lock()
	vmid, err := c.CloneFree(r.Template, v.DisplayName)
	j.cloneMu.Unlock()
	if err != nil {
		return "", 0, err
	}
	dropIPs(job.Server, vmid)
	j.update(job, func(x *Job) { x.VMID = vmid })
	kept := func(e error) error {
		return fmt.Errorf("%v (la VM %d est conservée pour examen ; supprimez-la depuis « Mes VM »)", e, vmid)
	}
	stop := func(e error) (string, int, error) {
		if i := interrupted(c, vmid); i == errDeleted {
			return "", vmid, i
		} else if i != nil {
			e = i
		}
		return "", vmid, kept(e)
	}
	isoName := pve.ISOName(vmid)
	if !r.viaAgent {
		step("envoi du CD de configuration")
		if err := c.UploadISO(isoName, iso); err != nil {
			return stop(err)
		}
	}
	step("réglages (processeurs, mémoire, cartes réseau)")
	set := url.Values{"cores": {strconv.Itoa(v.CPUs)}, "memory": {strconv.Itoa(v.MemMB)}, "agent": {"1"}}
	if !r.viaAgent {
		set.Set("ide2", c.ISOVolume(isoName)+",media=cdrom")
	}
	set.Set("net0", "e1000,bridge="+pf.WAN) // em0 = WAN, puis em1… dans l'ordre des cartes
	for i, f := range pf.Ifaces {
		set.Set(fmt.Sprintf("net%d", i+1), "e1000,bridge="+f.Bridge)
	}
	note := "VM Factory\nvmf-pfsense"
	for _, f := range pf.Ifaces {
		note += "\n" + pve.NoteIP(f.Bridge, f.IP)
	}
	set.Set("description", note)
	if err := c.SetConfig(vmid, set); err != nil {
		return stop(err)
	}
	step("démarrage")
	if err := c.Start(vmid); err != nil {
		return stop(err)
	}
	end := time.Now().Add(j.AgentWait)
	if r.viaAgent {
		step("attente de l'agent invité (premier démarrage)")
		if err := j.waitPing(c, vmid, end); err != nil {
			return stop(err)
		}
		step("dépôt de la configuration par l'agent invité")
		if err := writeFiles(c, vmid, PfStateDir, v.ConfigFiles); err != nil {
			return stop(err)
		}
		step("redémarrage pour appliquer la configuration")
		if err := c.Reboot(vmid); err != nil {
			return stop(err)
		}
		time.Sleep(j.Poll)
	}
	// labinit.sh installe config.xml, note l'instance, puis redémarre pfSense une dernière fois
	step("installation de la configuration par pfSense")
	for {
		if id, err := c.AgentReadFile(vmid, PfStateDir+"/instance-id"); err == nil && strings.TrimSpace(id) == instance {
			break
		}
		if time.Now().After(end) {
			return stop(fmt.Errorf("pfSense n'a pas installé sa configuration après %s : regardez sa console", j.AgentWait))
		}
		if e := interrupted(c, vmid); e != nil {
			return stop(e)
		}
		time.Sleep(j.Poll)
	}
	step("redémarrage de pfSense avec sa configuration")
	lan := pf.Ifaces[0].IP
	var ips []string
	for {
		if got, err := c.AgentIPv4(vmid); err == nil && hasIP(got, lan) {
			ips = got
			break
		}
		if time.Now().After(end) {
			return stop(fmt.Errorf("pfSense configuré, mais son adresse %s n'apparaît pas après %s : regardez sa console", lan, j.AgentWait))
		}
		if e := interrupted(c, vmid); e != nil {
			return stop(e)
		}
		time.Sleep(j.Poll)
	}
	wan := ""
	for _, ip := range ips {
		if !ifaceIP(pf, ip) {
			wan = ip
		}
	}
	msg := fmt.Sprintf("pfSense %d prêt : interface web https://%s (depuis %s), compte admin", vmid, lan, pf.Ifaces[0].Bridge)
	if wan != "" {
		msg += ", WAN " + wan
	}
	if !r.viaAgent {
		step("remplacement du CD de configuration par un CD vide")
		err := emptyCD(c, vmid)
		if err != nil { // pas de CD vide : lecteur vidé (le CD de configuration contient le mot de passe)
			err = c.SetConfig(vmid, url.Values{"ide2": {"none,media=cdrom"}})
		}
		if err != nil {
			msg += " (CD non éjecté : " + err.Error() + ")"
		} else if err := c.DeleteISO(isoName); err != nil {
			msg += " (CD resté sur le stockage " + cfg.ISOStorage + " : " + err.Error() + ")"
		}
	}
	return msg, vmid, nil
}

// emptyCD : CD vide (sans réglage ni mot de passe) laissé dans le lecteur de pfSense. Son agent regarde le lecteur
// toutes les 20 s pour recevoir les modifications ; lecteur vide, FreeBSD écrirait « g_vfs_done() … error = 6 » sur
// la console à chaque fois. Il prend directement la place du CD en cours (jamais de lecteur vide entre les deux) et a
// la même taille que lui (pfCDSize). Supprimé avec la VM.
func emptyCD(c *pve.Client, vmid int) error {
	name := pve.EmptyISOName(vmid)
	if in, err := c.DriveHas(vmid, name); err == nil && in {
		return nil // déjà en place
	}
	_ = c.DeleteISO(name) // CD vide d'une VM précédente de même numéro
	data := isogen.BuildSized("VMFVIDE", []isogen.File{{Name: "LISEZMOI.TXT", Data: []byte("CD vide de VM Factory : evite les messages du lecteur vide sur la console de pfSense.\r\n")}}, pfCDSize)
	if err := c.UploadISO(name, data); err != nil {
		return err
	}
	return c.SetConfig(vmid, url.Values{"ide2": {c.ISOVolume(name) + ",media=cdrom"}})
}

func hasIP(list []string, ip string) bool {
	for _, x := range list {
		if x == ip {
			return true
		}
	}
	return false
}

// isPfSense : VM créée par VM Factory comme pfSense (exclue des mises à jour Debian).
func isPfSense(cfg pve.Config, vmid int) bool {
	_, ok := cfg.PfSenses[vmid]
	return ok
}
