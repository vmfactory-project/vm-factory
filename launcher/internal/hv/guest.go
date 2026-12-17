package hv

// Exécution de commandes dans une VM allumée, par les outils invités de l'hyperviseur (Guest Additions de VirtualBox,
// VMware Tools / open-vm-tools). Sert à la partie « Ajouter des logiciels » du lanceur : copier un script dans la VM,
// le lancer avec un compte de la VM, récupérer son journal. Fonctionne aussi pour les VM adoptées, si leurs outils
// invités sont installés et que l'utilisateur donne un compte.

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// GuestCreds : compte de la VM utilisé par les outils invités.
// Linux : un compte avec sudo (ou root). Windows : le compte Administrateur intégré (seul à obtenir les droits complets).
type GuestCreds struct{ User, Password string }

// GuestExec : implémenté par VirtualBox et VMware.
type GuestExec interface {
	// GuestCopy copie des fichiers (nom -> contenu) dans le dossier dir de la VM.
	GuestCopy(s VMSpec, c GuestCreds, dir string, files map[string][]byte) error
	// GuestRun lance exe avec args dans la VM et attend sa fin. out reçoit la sortie ligne par ligne quand
	// l'hyperviseur la transmet (VirtualBox) ; VMware ne la transmet pas : lire alors le journal avec GuestFetch.
	GuestRun(s VMSpec, c GuestCreds, exe string, args []string, out func(string)) (string, error)
	// GuestFetch lit un fichier de la VM.
	GuestFetch(s VMSpec, c GuestCreds, path string) ([]byte, error)
}

// guestPath : chemin d'un fichier dans la VM (séparateur selon le système invité).
func guestPath(osName, dir, name string) string {
	if osName == "windows" {
		return strings.TrimRight(dir, `\`) + `\` + name
	}
	return strings.TrimRight(dir, "/") + "/" + name
}

// writeTemp écrit les fichiers dans un dossier temporaire de l'hôte (à supprimer par l'appelant).
func writeTemp(files map[string][]byte) (string, []string, error) {
	tmp, err := os.MkdirTemp("", "vmfactory-guest-*")
	if err != nil {
		return "", nil, err
	}
	var paths []string
	for name, data := range files {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			os.RemoveAll(tmp)
			return "", nil, err
		}
		paths = append(paths, p)
	}
	return tmp, paths, nil
}

// runLines : lance une commande en transmettant sa sortie ligne par ligne (repli : Run, puis les lignes à la fin).
func runLines(r Runner, out func(string), name string, args ...string) (string, error) {
	if lr, ok := r.(interface {
		RunLines(func(string), string, ...string) (string, error)
	}); ok && out != nil {
		return lr.RunLines(out, name, args...)
	}
	s, err := r.Run(name, args...)
	if out != nil {
		for _, l := range strings.Split(s, "\n") {
			out(strings.TrimRight(l, "\r"))
		}
	}
	return s, err
}

// RunLines : comme Run, en transmettant la sortie au fil de l'eau (installation d'un logiciel dans une VM).
func (e ExecRunner) RunLines(out func(string), name string, args ...string) (string, error) {
	if e.Log != nil {
		e.Log("$ " + quoteCmd(name, args))
	}
	cmd := exec.Command(name, args...)
	pr, pw, err := os.Pipe()
	if err != nil {
		return e.Run(name, args...)
	}
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return "", fmt.Errorf("%s : %w", name, err)
	}
	pw.Close()
	var all strings.Builder
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		all.WriteString(l + "\n")
		out(l)
	}
	pr.Close()
	werr := cmd.Wait()
	s := strings.TrimSpace(all.String())
	if werr != nil {
		return s, fmt.Errorf("%s : %w\n%s", name, werr, s)
	}
	return s, nil
}

// ---- VirtualBox : VBoxManage guestcontrol (Guest Additions) ----

// guestAuth : compte de la VM ; le mot de passe passe par un fichier temporaire (pas dans la liste des processus).
func (v *VBox) guestAuth(c GuestCreds) ([]string, func(), error) {
	f, err := os.CreateTemp("", "vmfactory-pw-*")
	if err != nil {
		return nil, nil, err
	}
	_, _ = f.WriteString(c.Password)
	f.Close()
	return []string{"--username", c.User, "--passwordfile", f.Name()}, func() { os.Remove(f.Name()) }, nil
}

func (v *VBox) GuestCopy(s VMSpec, c GuestCreds, dir string, files map[string][]byte) error {
	tmp, paths, err := writeTemp(files)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	auth, done, err := v.guestAuth(c)
	if err != nil {
		return err
	}
	defer done()
	// Séparateur final obligatoire : sans lui, VirtualBox 7 refuse (« Destination "/tmp" already exists and is a directory »)
	sep := "/"
	if s.OS == "windows" {
		sep = `\`
	}
	args := append([]string{"guestcontrol", v.ref(s), "copyto"}, auth...)
	args = append(append(args, "--target-directory", strings.TrimRight(dir, `/\`)+sep), paths...)
	_, err = v.R.Run(v.Bin, args...)
	return guestErr(err)
}

func (v *VBox) GuestRun(s VMSpec, c GuestCreds, exe string, args []string, out func(string)) (string, error) {
	auth, done, err := v.guestAuth(c)
	if err != nil {
		return "", err
	}
	defer done()
	a := append([]string{"guestcontrol", v.ref(s), "run"}, auth...)
	a = append(append(a, "--exe", exe, "--wait-stdout", "--wait-stderr", "--"), args...)
	o, err := runLines(v.R, out, v.Bin, a...)
	return o, guestErr(err)
}

func (v *VBox) GuestFetch(s VMSpec, c GuestCreds, path string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "vmfactory-guest-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	auth, done, err := v.guestAuth(c)
	if err != nil {
		return nil, err
	}
	defer done()
	args := append([]string{"guestcontrol", v.ref(s), "copyfrom"}, auth...)
	args = append(args, "--target-directory", tmp, path)
	if _, err := v.R.Run(v.Bin, args...); err != nil {
		return nil, guestErr(err)
	}
	return os.ReadFile(filepath.Join(tmp, guestBase(path)))
}

// ---- VMware : vmrun (VMware Tools / open-vm-tools) ----

func (v *VMware) guestArgs(c GuestCreds) []string {
	return []string{"-T", "ws", "-gu", c.User, "-gp", c.Password}
}

func (v *VMware) GuestCopy(s VMSpec, c GuestCreds, dir string, files map[string][]byte) error {
	tmp, paths, err := writeTemp(files)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, p := range paths {
		args := append(v.guestArgs(c), "copyFileFromHostToGuest", v.vmxPath(s), p, guestPath(s.OS, dir, filepath.Base(p)))
		if _, err := v.R.Run(v.Vmrun, args...); err != nil {
			return guestErr(err)
		}
	}
	return nil
}

func (v *VMware) GuestRun(s VMSpec, c GuestCreds, exe string, args []string, out func(string)) (string, error) {
	a := append(v.guestArgs(c), "runProgramInGuest", v.vmxPath(s), exe)
	o, err := v.R.Run(v.Vmrun, append(a, args...)...)
	if err != nil && strings.Contains(err.Error(), "non-zero exit code") {
		err = nil // le code de sortie est relu dans le journal du script (GuestFetch)
	}
	return o, guestErr(err)
}

func (v *VMware) GuestFetch(s VMSpec, c GuestCreds, path string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "vmfactory-guest-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dst := filepath.Join(tmp, guestBase(path))
	args := append(v.guestArgs(c), "copyFileFromGuestToHost", v.vmxPath(s), path, dst)
	if _, err := v.R.Run(v.Vmrun, args...); err != nil {
		return nil, guestErr(err)
	}
	return os.ReadFile(dst)
}

func guestBase(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// guestErr : messages des outils invités traduits en conseils compréhensibles par un utilisateur.
func guestErr(err error) error {
	if err == nil {
		return nil
	}
	m := strings.ToLower(err.Error())
	switch {
	case strings.Contains(m, "not ready") || strings.Contains(m, "guest execution service") || strings.Contains(m, "vmware tools are not running") || strings.Contains(m, "tools are not running"):
		return fmt.Errorf("les outils invités de la VM ne répondent pas (Guest Additions ou VMware Tools absents, ou VM encore en cours de démarrage) : attendez la fin du démarrage, ou installez-les. Détail : %v", err)
	case strings.Contains(m, "not able to logon") || strings.Contains(m, "invalid user name or password") || strings.Contains(m, "the specified user") || strings.Contains(m, "authentication"):
		return fmt.Errorf("compte ou mot de passe refusé par la VM : vérifiez-les (Windows : compte Administrateur activé). Détail : %v", err)
	}
	return err
}
