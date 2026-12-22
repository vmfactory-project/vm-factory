package plan

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"net/netip"
	"strings"
	"text/template"

	"vmfactory/launcher/internal/model"
)

// Le config.xml est généré ici (côté lanceur). L'agent pfSense se contente de le
// copier dans /cf/conf/. Le mot de passe admin y est déjà chiffré par le lanceur (<sha512-hash>, voir sha512crypt.go).
// <version> volontairement ancienne : pfSense met à jour lui-même les vieux config.xml au démarrage (2.7.2 : 23.3, 2.9.0 : 24.5).
// Chaque règle de pare-feu a un <tracker> unique : pfSense 2.9 plante à la mise à jour (fix_config_artifacts,
// str_increment sur une chaîne vide) si AUCUNE règle n'en a, et la configuration n'est alors pas chargée.

type pfIface struct {
	Key, Dev, Descr, IP string
	Prefix              int
	DHCPFrom, DHCPTo    string // serveur DHCP de pfSense sur ce réseau (vide = non)
}

type pfRef struct{ Key, Name string }

type pfData struct {
	Hostname  string
	Domain    string
	Ifaces    []pfIface
	StrictDMZ bool
	DMZKey    string
	OtherKeys []pfRef // interfaces à protéger de la DMZ
	// Redirections DNS : les noms d'une zone (ex. labo.internal) sont demandés au serveur DNS d'une VM du labo
	Overrides     []pfOverride
	UnboundCustom string // options Unbound supplémentaires (base64, format de config.xml)
	// Relais DHCP (Services > DHCP Relay) : interfaces relayées et serveurs, listes séparées par des virgules
	RelayIfaces, RelayServers string
	HasDHCP                   bool
	AdminHash                 string // mot de passe admin chiffré (crypt SHA-512)
	// Serveurs DNS de pfSense : requêtes des VM transmises à ces serveurs (Unbound en mode « forwarding »)
	DNSServers []string
}

type pfOverride struct{ Domain, IP string }

func xe(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

var pfTmpl = template.Must(template.New("pf").Funcs(template.FuncMap{"x": xe, "add": func(a, b int) int { return a + b }}).Parse(`<?xml version="1.0"?>
<pfsense>
	<version>23.3</version>
	<lastchange></lastchange>
	<system>
		<optimization>normal</optimization>
		<hostname>{{x .Hostname}}</hostname>
		<domain>{{x .Domain}}</domain>
{{- if .DNSServers}}
{{- range .DNSServers}}
		<dnsserver>{{x .}}</dnsserver>
{{- end}}
{{- else}}
		<dnsallowoverride></dnsallowoverride>
{{- end}}
		<!-- Console en AZERTY (clavier français) à chaque démarrage ; pfSense n'a pas de réglage pour ça -->
		<shellcmd>/usr/sbin/kbdcontrol -l fr &lt; /dev/ttyv0 &gt; /dev/null 2&gt;&amp;1</shellcmd>
		<!-- Pas de recherche de mise à jour sur le tableau de bord : elle rendait la première connexion web très lente -->
		<firmware><disablecheck></disablecheck></firmware>
		<group>
			<name>all</name>
			<description>All Users</description>
			<scope>system</scope>
			<gid>1998</gid>
		</group>
		<group>
			<name>admins</name>
			<description>System Administrators</description>
			<scope>system</scope>
			<gid>1999</gid>
			<member>0</member>
			<priv>page-all</priv>
		</group>
		<user>
			<name>admin</name>
			<descr>System Administrator</descr>
			<scope>system</scope>
			<groupname>admins</groupname>
			<sha512-hash>{{x .AdminHash}}</sha512-hash>
			<uid>0</uid>
			<priv>user-shell-access</priv>
		</user>
		<nextuid>2000</nextuid>
		<nextgid>2000</nextgid>
		<timezone>Europe/Paris</timezone>
		<timeservers>2.pfsense.pool.ntp.org</timeservers>
		<language>fr_FR</language>
		<webgui>
			<protocol>https</protocol>
			<loginautocomplete></loginautocomplete>
		</webgui>
		<ssh>
			<enable>enabled</enable>
		</ssh>
		<disablenatreflection>yes</disablenatreflection>
		<disablesegmentationoffloading></disablesegmentationoffloading>
		<disablelargereceiveoffloading></disablelargereceiveoffloading>
		<!-- Configuration déjà faite par VM Factory : pas d'assistant de premier démarrage (qui redemanderait le mot de passe) -->
		<shellcmd>rm -f /cf/conf/trigger_initial_wizard /conf/trigger_initial_wizard</shellcmd>
	</system>
	<interfaces>
		<wan>
			<enable></enable>
			<if>em0</if>
			<descr>WAN</descr>
			<ipaddr>dhcp</ipaddr>
			<spoofmac></spoofmac>
		</wan>
{{- range .Ifaces}}
		<{{.Key}}>
			<enable></enable>
			<if>{{.Dev}}</if>
			<descr>{{x .Descr}}</descr>
			<ipaddr>{{.IP}}</ipaddr>
			<subnet>{{.Prefix}}</subnet>
		</{{.Key}}>
{{- end}}
	</interfaces>
	<unbound>
		<enable></enable>
{{- if .DNSServers}}
		<forwarding></forwarding>
{{- end}}
{{- range .Overrides}}
		<domainoverrides>
			<domain>{{x .Domain}}</domain>
			<ip>{{x .IP}}</ip>
			<descr>Zone fournie par la VM du laboratoire</descr>
		</domainoverrides>
{{- end}}
{{- if .UnboundCustom}}
		<custom_options>{{.UnboundCustom}}</custom_options>
{{- end}}
	</unbound>
	<nat>
		<outbound>
			<mode>automatic</mode>
		</outbound>
	</nat>
	<filter>
{{- if .StrictDMZ}}
{{- range $i, $o := .OtherKeys}}
		<rule>
			<tracker>{{add 1000000100 $i}}</tracker>
			<type>block</type>
			<interface>{{$.DMZKey}}</interface>
			<ipprotocol>inet</ipprotocol>
			<source><network>{{$.DMZKey}}</network></source>
			<destination><network>{{$o.Key}}</network></destination>
			<descr>DMZ isolee : acces vers {{x $o.Name}} interdit</descr>
		</rule>
{{- end}}
{{- end}}
{{- range $i, $f := .Ifaces}}
		<rule>
			<tracker>{{add 1000000200 $i}}</tracker>
			<type>pass</type>
			<interface>{{$f.Key}}</interface>
			<ipprotocol>inet</ipprotocol>
			<source><network>{{$f.Key}}</network></source>
			<destination><any></any></destination>
			<descr>{{if and $.StrictDMZ (eq $f.Key $.DMZKey)}}Autoriser le reste (Internet, pfSense) depuis {{x $f.Descr}}, apres les blocages ci-dessus{{else}}Autoriser tout depuis {{x $f.Descr}}{{end}}</descr>
		</rule>
{{- end}}
	</filter>
{{- if .RelayIfaces}}
	<!-- Relais DHCP : les demandes de ces réseaux sont transmises au serveur DHCP du labo (format pfSense 2.7) -->
	<dhcrelay>
		<enable></enable>
		<interface>{{.RelayIfaces}}</interface>
		<server>{{.RelayServers}}</server>
		<carpstatusvip>none</carpstatusvip>
	</dhcrelay>
{{- end}}
{{- if .HasDHCP}}
	<!-- Serveur DHCP de pfSense (choisi à la création) : passerelle et DNS = pfSense sur chaque réseau -->
	<dhcpd>
{{- range .Ifaces}}{{if .DHCPFrom}}
		<{{.Key}}>
			<enable></enable>
			<range>
				<from>{{x .DHCPFrom}}</from>
				<to>{{x .DHCPTo}}</to>
			</range>
		</{{.Key}}>
{{- end}}{{end}}
	</dhcpd>
{{- end}}
	<syslog></syslog>
	<!-- Tableau de bord : les blocs habituels (vide, pfSense n'affiche rien) -->
	<widgets>
		<sequence>system_information:col1:open:0,interfaces:col2:open:0,gateways:col2:open:0</sequence>
		<period>10</period>
	</widgets>
</pfsense>
`))

// PfSenseConfig construit le config.xml de la VM pfSense du laboratoire.
// Correspondance fixe : em0 = WAN (NAT), em1.. = sous-réseaux dans l'ordre du plan.
// Le premier sous-réseau devient "LAN" (règle anti-verrouillage de pfSense : interface web joignable depuis lui).
func PfSenseConfig(lab *Lab, router *VM, feats []featCfg, overrides []pfOverride, dns []string, adminPass string) ([]byte, error) {
	if adminPass == "" {
		adminPass = "pfsense"
	}
	d := pfData{Hostname: router.Name, Domain: "labo.internal", Overrides: overrides, AdminHash: sha512Crypt(adminPass, newSalt())}
	for _, s := range dns {
		if a, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
			d.DNSServers = append(d.DNSServers, a.String())
		}
	}
	if len(overrides) > 0 {
		// Unbound ignore par défaut les réponses « privées » (RFC 1918) venant d'un serveur redirigé : on déclare ces zones comme internes.
		var o strings.Builder
		o.WriteString("server:\n")
		for _, ov := range overrides {
			fmt.Fprintf(&o, "private-domain: \"%s\"\ndomain-insecure: \"%s\"\n", ov.Domain, ov.Domain)
		}
		d.UnboundCustom = base64.StdEncoding.EncodeToString([]byte(o.String()))
	}
	for _, f := range feats {
		if f.ID == "strict-dmz" {
			d.StrictDMZ = true
		}
	}
	for i, s := range lab.Subnets {
		p, err := netip.ParsePrefix(s.CIDR)
		if err != nil {
			return nil, err
		}
		key := pfKey(i)
		d.Ifaces = append(d.Ifaces, pfIface{Key: key, Dev: fmt.Sprintf("em%d", i+1), Descr: s.Name, IP: s.Gateway, Prefix: p.Bits(), DHCPFrom: s.DHCPFrom, DHCPTo: s.DHCPTo})
		if s.DHCPFrom != "" {
			d.HasDHCP = true
		}
		if strings.EqualFold(s.Name, "lan_dmz") {
			d.DMZKey = key
		} else {
			d.OtherKeys = append(d.OtherKeys, pfRef{Key: key, Name: s.Name})
		}
	}
	if _, err := DHCPPatch(lab.Subnets); err != nil { // mêmes contrôles qu'après la création (plages, relais en même temps)
		return nil, err
	}
	rIf, rSrv, err := RelayConfig(lab.Subnets)
	if err != nil {
		return nil, err
	}
	d.RelayIfaces, d.RelayServers = strings.Join(rIf, ","), strings.Join(rSrv, ",")
	if d.StrictDMZ && d.DMZKey == "" {
		return nil, fmt.Errorf("strict-dmz demandé mais aucun réseau lan_dmz")
	}
	var b bytes.Buffer
	if err := pfTmpl.Execute(&b, d); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// pfKey : nom de l'interface dans pfSense du i-ème réseau du plan (lan, opt1, opt2…).
func pfKey(i int) string {
	if i == 0 {
		return "lan"
	}
	return fmt.Sprintf("opt%d", i)
}

// RelayConfig : relais DHCP de pfSense d'après le plan (une seule configuration : liste d'interfaces, liste de serveurs).
func RelayConfig(subnets []model.Subnet) (ifaces, servers []string, err error) {
	seen := map[string]bool{}
	for i, s := range subnets {
		if s.Relay == "" {
			continue
		}
		ip, err := netip.ParseAddr(s.Relay)
		p, _ := netip.ParsePrefix(s.CIDR)
		if err != nil || !ip.Is4() {
			return nil, nil, fmt.Errorf("%s : adresse du serveur DHCP invalide (%q)", s.Name, s.Relay)
		}
		if p.Contains(ip) {
			return nil, nil, fmt.Errorf("%s : le serveur DHCP %s est sur ce même réseau, le relais est inutile", s.Name, s.Relay)
		}
		ifaces = append(ifaces, pfKey(i))
		if !seen[s.Relay] {
			seen[s.Relay] = true
			servers = append(servers, s.Relay)
		}
	}
	return ifaces, servers, nil
}

// phpStr : chaîne PHP entre apostrophes.
func phpStr(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(s) + "'"
}

func phpList(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = phpStr(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// phpPatch entoure le corps d'une modification : fonctions de pfSense, erreurs transformées en message + code 1.
// Le corps affiche un court message (echo) en cas de succès, ou appelle fail("…").
func phpPatch(desc, body string) []byte {
	return []byte(`<?php
// Modification ponctuelle envoyée par VM Factory : ` + desc + `
// Exécutée une seule fois par l'agent labinit.sh ; le reste de la configuration n'est pas touché.
// Lancé depuis le CD : le script se copie sur le disque et se relance de là, sans fichier du CD ouvert. Sinon les
// services qu'il démarre (relais DHCP…) gardent patch.php ouvert, le CD reste monté et le suivant n'est jamais lu.
if (strpos(__FILE__, "/mnt/labcfg/") === 0) {
	$run = "/var/db/labinit/patch.tmp";
	if (!copy(__FILE__, $run)) { echo "copie du script impossible"; exit(1); }
	passthru("exec 3>&- 4>&- 5>&- 6>&- 7>&- 8>&- 9>&-; exec " . PHP_BINARY . " -f $run 2>&1", $rc);
	@unlink($run);
	exit($rc);
}
require_once("config.inc");
require_once("util.inc");
require_once("interfaces.inc");
require_once("services.inc");
function fail($m) { echo $m; exit(1); }
try {
` + body + `
} catch (Throwable $e) {
	fail("erreur PHP : " . $e->getMessage());
}
exit(0);
`)
}

// RelayPatch : script de modification qui règle le relais DHCP de pfSense exactement comme dans le plan
// (ajout, changement ou retrait), sans toucher au reste. Refusé par pfSense si son propre serveur DHCP est actif.
func RelayPatch(subnets []model.Subnet) ([]byte, error) {
	body, err := relayBody(subnets)
	if err != nil {
		return nil, err
	}
	return phpPatch("relais DHCP", body), nil
}

func relayBody(subnets []model.Subnet) (string, error) {
	ifs, srv, err := RelayConfig(subnets)
	if err != nil {
		return "", err
	}
	body := `	$ifs = ` + phpList(ifs) + `;
	$srv = ` + phpList(srv) + `;
	foreach ($ifs as $i) {
		if (config_get_path("interfaces/$i") === null) fail("interface $i absente de pfSense");
	}
	if (count($ifs) > 0) {
		$dh = config_get_path('dhcpd', []);
		foreach ((is_array($dh) ? $dh : []) as $if => $d) {
			if (is_array($d) && isset($d['enable'])) fail("le serveur DHCP de pfSense est actif sur $if : désactivez-le (Services > Serveur DHCP) puis recommencez");
		}
		config_set_path('dhcrelay', ['enable' => '', 'interface' => implode(',', $ifs), 'server' => implode(',', $srv), 'carpstatusvip' => 'none']);
		write_config("VM Factory : relais DHCP (" . implode(',', $ifs) . " -> " . implode(',', $srv) . ")");
		services_dhcrelay_configure();
		echo "relais DHCP actif : " . implode(',', $ifs) . " -> " . implode(',', $srv);
	} else {
		config_del_path('dhcrelay');
		write_config("VM Factory : relais DHCP retiré");
		services_dhcrelay_configure();
		echo "relais DHCP retiré";
	}`
	return body, nil
}

// DHCPPatch : script de modification qui active le serveur DHCP de pfSense sur les réseaux qui ont une plage
// (DHCPFrom-DHCPTo) et le désactive sur les autres (leurs réglages sont gardés, seule la case « Activer » change).
// pfSense n'accepte pas son serveur DHCP et le relais DHCP en même temps.
func DHCPPatch(subnets []model.Subnet) ([]byte, error) {
	body, err := dhcpBody(subnets)
	if err != nil {
		return nil, err
	}
	return phpPatch("serveur DHCP de pfSense", body), nil
}

// DHCPRelayPatch : serveur DHCP et relais DHCP réglés ensemble, dans l'ordre que pfSense accepte (on retire d'abord
// ce qui gêne : le serveur DHCP avant d'activer le relais, le relais avant d'activer le serveur DHCP).
func DHCPRelayPatch(subnets []model.Subnet) ([]byte, error) {
	d, err := dhcpBody(subnets)
	if err != nil {
		return nil, err
	}
	r, err := relayBody(subnets)
	if err != nil {
		return nil, err
	}
	relay := false
	for _, s := range subnets {
		if s.Relay != "" {
			relay = true
		}
	}
	body := r + "\n\techo \" ; \";\n" + d
	if relay {
		body = d + "\n\techo \" ; \";\n" + r
	}
	return phpPatch("serveur et relais DHCP", body), nil
}

func dhcpBody(subnets []model.Subnet) (string, error) {
	var want, all []string
	enabled := false
	for i, s := range subnets {
		k := pfKey(i)
		all = append(all, k)
		if s.DHCPFrom == "" && s.DHCPTo == "" {
			continue
		}
		p, err := netip.ParsePrefix(s.CIDR)
		if err != nil {
			return "", fmt.Errorf("%s : réseau invalide", s.Name)
		}
		p = p.Masked()
		a, err1 := netip.ParseAddr(s.DHCPFrom)
		b, err2 := netip.ParseAddr(s.DHCPTo)
		switch {
		case err1 != nil || err2 != nil || !a.Is4() || !b.Is4():
			return "", fmt.Errorf("%s : plage DHCP invalide (%s - %s)", s.Name, s.DHCPFrom, s.DHCPTo)
		case !p.Contains(a) || !p.Contains(b):
			return "", fmt.Errorf("%s : la plage %s - %s doit être dans le réseau %s", s.Name, s.DHCPFrom, s.DHCPTo, p)
		case b.Less(a):
			return "", fmt.Errorf("%s : début de plage après la fin (%s - %s)", s.Name, s.DHCPFrom, s.DHCPTo)
		case a == p.Addr():
			return "", fmt.Errorf("%s : la plage ne peut pas commencer à l'adresse du réseau", s.Name)
		}
		if gw, err := netip.ParseAddr(s.Gateway); err == nil && !gw.Less(a) && !b.Less(gw) {
			return "", fmt.Errorf("%s : la plage %s - %s contient l'adresse de pfSense (%s)", s.Name, s.DHCPFrom, s.DHCPTo, s.Gateway)
		}
		if s.Relay != "" {
			return "", fmt.Errorf("%s : relais DHCP actif sur ce réseau, retirez-le d'abord", s.Name)
		}
		want = append(want, fmt.Sprintf("%s => [%s, %s]", phpStr(k), phpStr(a.String()), phpStr(b.String())))
		enabled = true
	}
	for _, s := range subnets {
		if enabled && s.Relay != "" {
			return "", fmt.Errorf("pfSense ne permet pas son serveur DHCP et le relais DHCP en même temps : retirez d'abord le relais (%s)", s.Name)
		}
	}
	body := `	$want = [` + strings.Join(want, ", ") + `];
	$all = ` + phpList(all) + `;
	if (count($want) > 0) {
		$r = config_get_path('dhcrelay', []);
		if (is_array($r) && isset($r['enable'])) fail("le relais DHCP de pfSense est actif : retirez-le d'abord (bouton Relais DHCP)");
	}
	$on = [];
	foreach ($all as $i) {
		if (config_get_path("interfaces/$i") === null) {
			if (isset($want[$i])) fail("interface $i absente de pfSense");
			continue;
		}
		if (isset($want[$i])) {
			$d = config_get_path("dhcpd/$i", []);
			if (!is_array($d)) $d = [];
			$d['enable'] = '';
			$d['range'] = ['from' => $want[$i][0], 'to' => $want[$i][1]];
			config_set_path("dhcpd/$i", $d);
			$on[] = "$i (" . $want[$i][0] . " - " . $want[$i][1] . ")";
		} elseif (config_get_path("dhcpd/$i/enable") !== null) {
			config_del_path("dhcpd/$i/enable");
		}
	}
	write_config("VM Factory : serveur DHCP de pfSense");
	services_dhcpd_configure();
	echo count($on) ? "serveur DHCP actif : " . implode(', ', $on) : "serveur DHCP désactivé";`
	return body, nil
}
