package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
)

// stopDuringCopy : « Tout arrêter » pendant la copie du disque d'une VM.
type stopDuringCopy struct {
	hv.DryRunner
	cancel func()
}

func (r *stopDuringCopy) Run(name string, args ...string) (string, error) {
	r.DryRunner.Run(name, args...)
	if r.cancel != nil && len(args) > 0 && args[0] == "clonemedium" && strings.Contains(strings.Join(args, " "), "vmf-b2") {
		r.cancel()
		return "", errors.New("commande interrompue")
	}
	return "", nil
}

// Les VM du lot interrompu disparaissent (état et fichiers) ; une VM créée avant n'est pas touchée.
func TestStopDuringCreation(t *testing.T) {
	old := diskFree
	diskFree = func(string) int64 { return 1000 * gb }
	defer func() { diskFree = old }()
	r := &stopDuringCopy{}
	e := &Env{DataDir: t.TempDir(), Net: &fakeNet{}, Catalog: cat(),
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: r, Bin: "VBoxManage"}, nil }}
	if err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{{Name: "a1", Template: "debian-cli"}}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.Ctx, r.cancel = ctx, cancel
	err := e.AddVMs(AddRequest{Hypervisor: "virtualbox", VMs: []model.VMRequest{
		{Name: "b1", Template: "debian-cli"}, {Name: "b2", Template: "debian-cli"}, {Name: "b3", Template: "debian-cli"}}})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("attendu ErrStopped, obtenu %v", err)
	}
	var names []string
	for _, v := range e.loadEnv("virtualbox").Request.VMs {
		names = append(names, v.Name)
	}
	if strings.Join(names, ",") != "a1" {
		t.Errorf("seule a1 doit rester, obtenu %v", names)
	}
	all := strings.Join(r.Calls, "\n")
	for _, n := range []string{"vmf-b1", "vmf-b2"} {
		if !strings.Contains(all, "unregistervm "+n+" --delete") {
			t.Errorf("%s non supprimée :\n%s", n, all)
		}
	}
	if strings.Contains(all, "createvm --name vmf-b3") || strings.Contains(all, "unregistervm vmf-a1") {
		t.Errorf("b3 ne doit pas être créée et a1 ne doit pas être touchée :\n%s", all)
	}
}
