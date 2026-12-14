package deploy

// Ajout de logiciels dans une VM existante (partie « 4. Ajouter des logiciels » du lanceur).
// Les scripts sont publiés par l'enseignant dans le dossier scripts/ du serveur (catalogue : id, version, empreinte).
// Le lanceur les télécharge (copie gardée sur le PC), les copie dans la VM allumée par ses outils invités, les lance
// en administrateur (Linux : sudo ; Windows : compte Administrateur intégré), suit leur journal et retient la version
// installée dans l'état de la VM, pour proposer ensuite les mises à jour.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
)

// ScriptRequest : installer (ou mettre à jour) un script dans une VM de l'environnement d'un hyperviseur.
type ScriptRequest struct {
	Hypervisor string            `json:"hypervisor"`
	VM         string            `json:"vm"`
	Script     string            `json:"script"`
	Params     map[string]string `json:"params"`
	User       string            `json:"user"`     // vide = compte par défaut (Linux : compte de la VM ; Windows : Administrateur)
	Password   string            `json:"password"` // vide = mot de passe par défaut du catalogue. Jamais enregistré.
}

var (
	reExit     = regexp.MustCompile(`VMF-EXIT:(-?\d+)`)
	reParamKey = regexp.MustCompile(`[^A-Za-z0-9]`)
)

// Fichiers et commandes dans la VM
const (
	linuxTmp   = "/tmp"
	linuxLogs  = "/var/log/vmfactory"
	winTmp     = `C:\Windows\Temp`
	winLogs    = `C:\ProgramData\VMFactory\logs`
	powershell = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
)

func (e *Env) findScript(id string) (model.Script, bool) {
	for _, s := range e.CurrentCatalog().Scripts {
		if s.ID == id {
			return s, true
		}
	}
	return model.Script{}, false
}

// ScriptConflict : raison pour laquelle ce script ne peut pas aller dans cette VM (vide = possible).
// installed : scripts déjà installés ; features : fonctionnalités cochées à la création.
func ScriptConflict(sc model.Script, all []model.Script, installed map[string]string, features []string) string {
	has := map[string]bool{}
	for id := range installed {
		has[id] = true
	}
	for _, f := range features {
		has[f] = true
	}
	for _, c := range sc.Conflicts {
		if has[c] && c != sc.ID {
			return fmt.Sprintf("incompatible avec « %s », déjà présent dans cette VM", nameOf(c, all))
		}
	}
	for _, o := range all { // conflit déclaré dans l'autre sens (script déjà installé)
		if o.ID == sc.ID || !has[o.ID] {
			continue
		}
		for _, c := range o.Conflicts {
			if c == sc.ID {
				return fmt.Sprintf("incompatible avec « %s », déjà présent dans cette VM", o.Name)
			}
		}
	}
	return ""
}

func nameOf(id string, all []model.Script) string {
	for _, s := range all {
		if s.ID == id {
			return s.Name
		}
	}
	switch id {
	case "web-server":
		return "Serveur web (fonctionnalité)"
	}
	return id
}

// RunScript installe un script dans une VM allumée et retient sa version.
func (e *Env) RunScript(req ScriptRequest) error {
	sc, ok := e.findScript(req.Script)
	if !ok {
		return fmt.Errorf("script %q inconnu : actualisez la page (il a peut-être été retiré du serveur)", req.Script)
	}
	drv, err := e.Driver(req.Hypervisor)
	if err != nil {
		return err
	}
	gx, ok := drv.(hv.GuestExec)
	if !ok {
		return fmt.Errorf("cet hyperviseur ne permet pas d'agir dans une VM")
	}
	st := e.loadEnv(req.Hypervisor)
	idx := -1
	for i, r := range st.Request.VMs {
		if strings.EqualFold(r.Name, req.VM) && i < len(st.Specs) {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("VM %q introuvable", req.VM)
	}
	r, spec := st.Request.VMs[idx], st.Specs[idx]
	if strings.EqualFold(r.Name, st.Router) {
		return fmt.Errorf("pas de logiciel à ajouter dans pfSense depuis le lanceur")
	}
	osName := spec.OS
	file, ok := sc.Files[osName]
	if !ok {
		return fmt.Errorf("« %s » n'existe pas pour %s", sc.Name, map[string]string{"linux": "Linux", "windows": "Windows", "": "un système inconnu"}[osName])
	}
	for _, t := range e.CurrentCatalog().Templates { // modèle Linux d'une autre famille (AlmaLinux…) : script écrit pour Debian
		if t.ID == r.Template && !model.FamilyOK(sc.Families, t) {
			return fmt.Errorf("« %s » n'est pas encore prévu pour %s", sc.Name, t.Name)
		}
	}
	if why := ScriptConflict(sc, e.CurrentCatalog().Scripts, r.Scripts, r.Features); why != "" {
		return fmt.Errorf("« %s » : %s", sc.Name, why)
	}
	if drv.State(spec) != hv.StateRunning {
		return fmt.Errorf("%s est éteinte : démarrez-la, attendez son bureau ou son invite de connexion, puis recommencez", r.Name)
	}
	body, err := e.fetchFile(file.Path)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(body); file.SHA256 != "" && hex.EncodeToString(sum[:]) != file.SHA256 {
		return fmt.Errorf("le script %s téléchargé ne correspond pas au catalogue : actualisez la page et recommencez", sc.ID)
	}
	cat := e.CurrentCatalog()
	creds := hv.GuestCreds{User: req.User, Password: req.Password}
	if creds.User == "" {
		creds.User = DefaultScriptUser(osName, r.User, cat.Account.User)
	}
	if creds.Password == "" {
		creds.Password = cat.Account.Password
	}
	params := map[string]string{}
	for _, p := range sc.Params {
		v := strings.TrimSpace(req.Params[p.Key])
		if v == "" {
			v = p.Default
		}
		if v == "" && p.Required {
			return fmt.Errorf("champ « %s » obligatoire : renseignez-le puis relancez", p.Label)
		}
		params[p.Key] = v
	}

	e.logf("Installation de %s %s dans %s…", sc.Name, sc.Version, r.Name)
	files, exe, args, logPath := scriptPayload(osName, sc, body, params, creds.Password)
	dir := linuxTmp
	if osName == "windows" {
		dir = winTmp
	}
	if err := gx.GuestCopy(spec, creds, dir, files); err != nil {
		return err
	}
	out, err := gx.GuestRun(spec, creds, exe, args, func(l string) {
		if !strings.HasPrefix(l, "VMF-EXIT:") && strings.TrimSpace(l) != "" {
			e.logf("  %s", l)
		}
	})
	code, found := lastExit(out)
	if err != nil && !found { // VirtualBox signale aussi un code de sortie non nul : le marqueur suffit alors
		return err
	}
	if !found { // VMware ne transmet pas la sortie : on relit le journal du script dans la VM
		if b, ferr := gx.GuestFetch(spec, creds, logPath); ferr == nil {
			log := lastRun(string(b))
			for _, l := range strings.Split(log, "\n") {
				if l = strings.TrimRight(l, "\r"); strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "VMF-EXIT:") && !strings.HasPrefix(l, "=== ") {
					e.logf("  %s", l)
				}
			}
			code, found = lastExit(log)
		}
	}
	if !found {
		if osName == "linux" && (strings.Contains(out, "incorrect") || strings.Contains(out, "Sorry")) {
			return fmt.Errorf("sudo a refusé le mot de passe de %s : vérifiez le mot de passe du compte", creds.User)
		}
		return fmt.Errorf("le script n'a pas pu s'exécuter jusqu'au bout (journal dans la VM : %s)", logPath)
	}
	if code != 0 {
		return fmt.Errorf("« %s » a échoué (code %d) : voir le journal ci-dessus, ou %s dans la VM", sc.Name, code, logPath)
	}
	if err := e.updateState(EnvName(req.Hypervisor), req.Hypervisor, func(st *State) error {
		for i := range st.Request.VMs {
			if strings.EqualFold(st.Request.VMs[i].Name, r.Name) {
				if st.Request.VMs[i].Scripts == nil {
					st.Request.VMs[i].Scripts = map[string]string{}
				}
				st.Request.VMs[i].Scripts[sc.ID] = sc.Version
			}
		}
		return nil
	}); err != nil {
		return err
	}
	e.logf("%s %s installé dans %s.", sc.Name, sc.Version, r.Name)
	if sc.Message != "" {
		ip := r.IP
		if ip == "" {
			ip = "<adresse de " + r.Name + ">"
		}
		msg := strings.ReplaceAll(strings.ReplaceAll(sc.Message, "{ip}", ip), "{name}", r.Name)
		for k, v := range params { // {clé} = valeur d'un paramètre (ex. compte créé par le script)
			msg = strings.ReplaceAll(msg, "{"+k+"}", v)
		}
		e.logf("%s", msg)
	}
	return nil
}

// DefaultScriptUser : compte utilisé par défaut. Windows : Administrateur intégré (le seul compte dont les commandes
// lancées par les outils invités ont les droits complets) ; Linux : le compte de la VM (sudo).
func DefaultScriptUser(osName, vmUser, catalogUser string) string {
	if osName == "windows" {
		return "Administrateur"
	}
	if vmUser != "" {
		return vmUser
	}
	if catalogUser != "" {
		return catalogUser
	}
	return "labo"
}

func lastExit(out string) (int, bool) {
	m := reExit.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		return 0, false
	}
	n, _ := strconv.Atoi(m[len(m)-1][1])
	return n, true
}

// lastRun : dernière exécution d'un journal de script (chaque exécution commence par « === »).
func lastRun(log string) string {
	if i := strings.LastIndex(log, "=== "); i >= 0 {
		return log[i:]
	}
	return log
}

func envName(key string) string {
	return "VMF_P_" + strings.ToUpper(reParamKey.ReplaceAllString(key, "_"))
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

var utf8BOMBytes = []byte{0xEF, 0xBB, 0xBF}

// scriptPayload : fichiers à copier dans la VM, commande à lancer et journal du script dans la VM.
// Le script de l'enseignant reçoit ses paramètres dans des variables VMF_P_<CLÉ> ; une enveloppe générée le lance en
// administrateur, écrit tout dans un journal et termine par « VMF-EXIT:<code> », que le lanceur lit.
func scriptPayload(osName string, sc model.Script, body []byte, params map[string]string, password string) (map[string][]byte, string, []string, string) {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sortStrings(keys)
	id := sc.ID
	if osName == "windows" {
		logPath := winLogs + `\` + id + ".log"
		scriptName, runName := "vmf-"+id+"-script.ps1", "vmf-"+id+"-run.ps1"
		var w strings.Builder
		w.WriteString("# Généré par VM Factory : lance le script " + id + " et écrit son journal\r\n")
		w.WriteString("[Console]::OutputEncoding = [Text.Encoding]::UTF8\r\n")
		for _, k := range keys {
			w.WriteString("$env:" + envName(k) + " = " + psQuote(params[k]) + "\r\n")
		}
		w.WriteString("$env:VMF_SCRIPT = " + psQuote(id) + "; $env:VMF_VERSION = " + psQuote(sc.Version) + "\r\n")
		w.WriteString("New-Item -ItemType Directory -Force -Path '" + winLogs + "' | Out-Null\r\n")
		w.WriteString("$log = '" + logPath + "'\r\n")
		w.WriteString("Add-Content -Path $log -Encoding UTF8 -Value ('=== ' + (Get-Date -Format 'yyyy-MM-dd HH:mm:ss') + ' " + id + " " + sc.Version + "')\r\n")
		w.WriteString("& '" + powershell + "' -NoProfile -ExecutionPolicy Bypass -File '" + winTmp + `\` + scriptName + "' 2>&1 | ForEach-Object { $l = \"$_\"; Write-Output $l; Add-Content -Path $log -Encoding UTF8 -Value $l }\r\n")
		w.WriteString("$rc = $LASTEXITCODE; if ($null -eq $rc) { $rc = 0 }\r\n")
		w.WriteString("$m = \"VMF-EXIT:$rc\"; Write-Output $m; Add-Content -Path $log -Encoding UTF8 -Value $m\r\n")
		w.WriteString("Remove-Item -Force -ErrorAction SilentlyContinue '" + winTmp + `\` + scriptName + "', $PSCommandPath\r\n")
		w.WriteString("exit $rc\r\n")
		script := append(append([]byte{}, utf8BOMBytes...), []byte("[Console]::OutputEncoding = [Text.Encoding]::UTF8\r\n")...)
		script = append(script, trimBOM(body)...)
		files := map[string][]byte{scriptName: script, runName: append(append([]byte{}, utf8BOMBytes...), []byte(w.String())...)}
		return files, powershell, []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", winTmp + `\` + runName}, logPath
	}
	logPath := linuxLogs + "/" + id + ".log"
	scriptName, runName, launchName := "vmf-"+id+"-script.sh", "vmf-"+id+"-run.sh", "vmf-"+id+"-launch.sh"
	var w strings.Builder
	w.WriteString("#!/bin/bash\n# Généré par VM Factory : lance le script " + id + " en root et écrit son journal\n")
	// umask 022 : la session ouverte par les outils invités peut imposer 077 (fichiers illisibles par les services)
	w.WriteString("umask 022\nexport DEBIAN_FRONTEND=noninteractive VMF_SCRIPT=" + shQuote(id) + " VMF_VERSION=" + shQuote(sc.Version) + "\n")
	for _, k := range keys {
		w.WriteString("export " + envName(k) + "=" + shQuote(params[k]) + "\n")
	}
	w.WriteString("mkdir -p " + linuxLogs + "\nlog=" + logPath + "\n")
	// VM qui vient d'être créée : sa configuration (lab-init) peut encore installer des paquets ; on attend sa fin
	// (20 min au plus), sinon apt échoue (« Impossible d'obtenir le verrou /var/lib/dpkg/lock-frontend ») et les
	// services installés ne démarreraient pas (policy-rc.d posé pendant la configuration).
	w.WriteString("for i in $(seq 1 240); do [ \"$(systemctl show -p ActiveState --value lab-init-late.service 2>/dev/null)\" = activating ] || break\n" +
		"  [ \"$i\" = 1 ] && echo \"La VM termine sa configuration (installation en cours) : attente…\" | tee -a \"$log\"; sleep 5; done\n")
	// Autres installations en cours : au premier démarrage d'une VM neuve, les mises à jour automatiques de Debian
	// (apt-daily, en retard depuis la fabrication de l'image) lancent apt-get quelques minutes (dnf makecache sous
	// AlmaLinux) ; un apt-get de l'élève peut aussi tourner. On attend qu'ils aient fini (15 min au plus), puis apt attend
	// encore le verrou au lieu d'échouer (réglage posé seulement là où apt existe).
	w.WriteString("for i in $(seq 1 180); do pgrep -x 'apt|apt-get|dpkg|unattended-upgr|aptitude|dnf|dnf-3|dnf5' >/dev/null || break\n" +
		"  [ \"$i\" = 1 ] && echo \"Une autre installation est en cours dans la VM (mises à jour automatiques de Debian) : attente de sa fin…\" | tee -a \"$log\"; sleep 5; done\n")
	w.WriteString("command -v apt-get >/dev/null && mkdir -p /etc/apt/apt.conf.d && echo 'DPkg::Lock::Timeout \"600\";' > /etc/apt/apt.conf.d/90vmfactory-lock\n")
	w.WriteString("echo \"=== $(date '+%F %T') " + id + " " + sc.Version + "\" >> \"$log\"\n")
	w.WriteString("bash " + linuxTmp + "/" + scriptName + " < /dev/null 2>&1 | tee -a \"$log\"\n")
	w.WriteString("rc=${PIPESTATUS[0]}\necho \"VMF-EXIT:$rc\" | tee -a \"$log\"\n")
	w.WriteString("rm -f " + linuxTmp + "/" + scriptName + " \"$0\"\nexit $rc\n")
	// Lanceur : root direct, sinon sudo avec le mot de passe du compte (lu sur l'entrée standard)
	launch := "#!/bin/bash\n# Généré par VM Factory\nrun=" + linuxTmp + "/" + runName + "\n" +
		"if [ \"$(id -u)\" = 0 ]; then bash \"$run\"; rc=$?\n" +
		"else printf '%s\\n' " + shQuote(password) + " | sudo -S -p '' bash \"$run\"; rc=$?; fi\n" +
		"rm -f \"$0\"\nexit $rc\n"
	files := map[string][]byte{scriptName: body, runName: []byte(w.String()), launchName: []byte(launch)}
	return files, "/bin/bash", []string{linuxTmp + "/" + launchName}, logPath
}

func trimBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
