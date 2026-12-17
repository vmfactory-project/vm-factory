package deploy

import (
	"strings"
	"testing"

	"vmfactory/launcher/internal/model"
)

func TestScriptConflict(t *testing.T) {
	all := []model.Script{{ID: "nginx", Name: "Nginx", Conflicts: []string{"apache"}}, {ID: "apache", Name: "Apache"}, {ID: "glpi", Name: "GLPI", Conflicts: []string{"nginx", "web-server"}}}
	if why := ScriptConflict(all[1], all, map[string]string{"nginx": "1.0"}, nil); !strings.Contains(why, "Nginx") {
		t.Fatalf("conflit inverse non vu : %q", why)
	}
	if why := ScriptConflict(all[2], all, nil, []string{"web-server"}); why == "" {
		t.Fatal("conflit avec la fonctionnalité non vu")
	}
	if why := ScriptConflict(all[0], all, map[string]string{"nginx": "0.9"}, nil); why != "" {
		t.Fatalf("mise à jour refusée : %q", why)
	}
}

func TestScriptPayload(t *testing.T) {
	sc := model.Script{ID: "glpi", Version: "1.2"}
	files, exe, args, logp := scriptPayload("linux", sc, []byte("echo ok\n"), map[string]string{"db-pass": "a'b"}, "P@ss'w")
	if exe != "/bin/bash" || len(args) != 1 || args[0] != "/tmp/vmf-glpi-launch.sh" || logp != "/var/log/vmfactory/glpi.log" {
		t.Fatal(exe, args, logp)
	}
	run := string(files["vmf-glpi-run.sh"])
	if !strings.Contains(run, `export VMF_P_DB_PASS='a'\''b'`) || !strings.Contains(run, "VMF-EXIT:$rc") {
		t.Fatal(run)
	}
	if !strings.Contains(run, "lab-init-late.service") || !strings.Contains(run, `DPkg::Lock::Timeout "600";`) {
		t.Fatal("attente de la configuration / du verrou apt absente :\n" + run)
	}
	if !strings.Contains(string(files["vmf-glpi-launch.sh"]), `'P@ss'\''w' | sudo -S -p ''`) {
		t.Fatal(string(files["vmf-glpi-launch.sh"]))
	}
	files, exe, args, logp = scriptPayload("windows", sc, []byte("Write-Host 'é'\r\n"), map[string]string{"port": "8080"}, "x")
	if !strings.HasSuffix(exe, "powershell.exe") || args[len(args)-1] != `C:\Windows\Temp\vmf-glpi-run.ps1` || logp != `C:\ProgramData\VMFactory\logs\glpi.log` {
		t.Fatal(exe, args, logp)
	}
	if b := files["vmf-glpi-script.ps1"]; b[0] != 0xEF || !strings.Contains(string(files["vmf-glpi-run.ps1"]), "$env:VMF_P_PORT = '8080'") {
		t.Fatal("ps1")
	}
}

func TestLastExit(t *testing.T) {
	log := "=== 1 glpi 1.0\nVMF-EXIT:1\n=== 2 glpi 1.1\nok\nVMF-EXIT:0\n"
	if n, ok := lastExit(lastRun(log)); !ok || n != 0 {
		t.Fatal(n, ok)
	}
	if _, ok := lastExit("rien"); ok {
		t.Fatal("marqueur inventé")
	}
}
