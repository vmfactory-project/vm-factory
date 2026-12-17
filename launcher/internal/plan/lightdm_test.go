package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// lab.env des VM Linux se termine par lightdmEarly : relu par l'agent avec « . lab.env » (parfois sous « set -e »),
// il ne doit jamais échouer et doit finir sur une commande réussie, même sans lightdm (Debian CLI, AlmaLinux).
func TestLightdmEarlySourceable(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh absent")
	}
	f := filepath.Join(t.TempDir(), "lab.env")
	env := "LAB_INSTANCE_ID='abc'\nLAB_USER='student'\nLAB_LOGIN_USER='labo'\n" + lightdmEarly
	if err := os.WriteFile(f, []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	// Comme l'agent : new_id=$(. lab.env && echo "$LAB_INSTANCE_ID"), puis relecture sous set -e
	out, err := exec.Command("sh", "-c", `. "$1" && echo "$LAB_INSTANCE_ID"`, "sh", f).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "abc" {
		t.Fatalf("lab.env illisible : %v %q", err, out)
	}
	if out, err := exec.Command("sh", "-c", `set -e; set -a; . "$1"; set +a; echo ok`, "sh", f).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("lab.env échoue sous set -e : %v %q", err, out)
	}
}
