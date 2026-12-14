package hv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vmfactory/launcher/internal/plan"
)

func TestAddNamedPVNs(t *testing.T) {
	prefs := ".encoding = \"windows-1252\"\r\npref.namedPVNs.count = \"1\"\r\npref.namedPVNs0.name = \"perso\"\r\npref.namedPVNs0.pvnID = \"52 aa\"\r\n"
	out, ch := addNamedPVNs(prefs, [][2]string{{"vmf-x-lan_server", "11 22"}, {"perso2", "52 AA"}})
	if !ch {
		t.Fatal("aucun changement")
	}
	for _, want := range []string{"pref.namedPVNs.count = \"2\"\r\n", "pref.namedPVNs1.name = \"vmf-x-lan_server\"\r\n", "pref.namedPVNs1.pvnID = \"11 22\"\r\n", "pref.namedPVNs0.name = \"perso\""} {
		if !strings.Contains(out, want) {
			t.Fatalf("absent : %q dans\n%s", want, out)
		}
	}
	if _, ch := addNamedPVNs(out, [][2]string{{"vmf-x-lan_server", "11 22"}}); ch {
		t.Fatal("ajout en double")
	}
	out, _ = addNamedPVNs("", [][2]string{{"a", "1"}})
	if !strings.HasPrefix(out, ".encoding") || !strings.Contains(out, "pref.namedPVNs.count = \"1\"") {
		t.Fatal(out)
	}
}

func TestSegmentRename(t *testing.T) {
	prefs := ".encoding = \"UTF-8\"\npref.namedPVNs.count = \"2\"\npref.namedPVNs0.pvnID = \"11 22\"\npref.namedPVNs0.name = \"vmf-1d162f-lan_server\"\npref.namedPVNs1.name = \"perso\"\npref.namedPVNs1.pvnID = \"33 44\"\n"
	out, ch := addNamedPVNs(prefs, [][2]string{{"lan_server", "11 22"}, {"lan_x", "33 44"}})
	if !ch || !strings.Contains(out, `pref.namedPVNs0.name = "lan_server"`) || !strings.Contains(out, `pref.namedPVNs1.name = "perso"`) || !strings.Contains(out, `count = "2"`) {
		t.Fatalf("renommage incorrect :\n%s", out)
	}
	if _, ch := addNamedPVNs(out, [][2]string{{"lan_server", "11 22"}}); ch {
		t.Fatal("deuxième passage : rien ne devrait changer")
	}
}

// Workstation ouvert : un segment déjà déclaré (VM suivantes sur le réseau de pfSense) ne crée pas d'attente,
// donc pas d'avertissement ; un nouveau segment, si.
func TestRegisterSegmentsSkipsDeclared(t *testing.T) {
	old := WorkstationRunning
	WorkstationRunning = func() bool { return true }
	defer func() { WorkstationRunning = old }()
	dir := t.TempDir()
	v := &VMware{Pending: filepath.Join(dir, "pending.txt"), Prefs: filepath.Join(dir, "preferences.ini")}
	known := plan.NIC{Kind: "internal", Net: "lan_server", InternalName: "vmfactory-lan_server"}
	out, _ := addNamedPVNs("", [][2]string{{"lan_server", pvnID(known.InternalName)}})
	if err := os.WriteFile(v.Prefs, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	v.registerSegments([]plan.NIC{known})
	if v.WorkstationStatus()["segments_pending"] {
		t.Fatal("segment déjà déclaré : aucun avertissement attendu")
	}
	v.registerSegments([]plan.NIC{{Kind: "internal", Net: "lan_dmz", InternalName: "vmfactory-lan_dmz"}})
	if !v.WorkstationStatus()["segments_pending"] {
		t.Fatal("nouveau segment avec Workstation ouvert : attente attendue")
	}
}
