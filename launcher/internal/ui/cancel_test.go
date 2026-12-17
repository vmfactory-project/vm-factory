package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vmfactory/launcher/internal/deploy"
	"vmfactory/launcher/internal/fetch"
	"vmfactory/launcher/internal/hv"
	"vmfactory/launcher/internal/model"
)

// Téléchargement qui ne se termine jamais tout seul : seul le bouton « Annuler le téléchargement » l'arrête.
type slowNet struct{}

func (slowNet) Bytes(string) ([]byte, error) { return []byte("#!/bin/sh\n"), nil }
func (slowNet) Download(ctx context.Context, _, _, _ string, p fetch.Progress) error {
	p(10, 100)
	<-ctx.Done()
	return fetch.ErrCanceled
}

func TestCancelDownload(t *testing.T) {
	hw := model.Hardware{CPUs: 1, MemoryMB: 512, NICModel: "e1000", VBoxOSType: "Debian_64"}
	env := &deploy.Env{DataDir: t.TempDir(), Net: slowNet{},
		Catalog: model.Catalog{Templates: []model.Template{{ID: "debian-cli", Name: "Debian", OS: "linux", Role: "endpoint", Version: "v1", HW: hw,
			Disk: model.Disk{File: "templates/debian-cli/v1/disk.vmdk", SHA256: "00"}}}},
		Driver: func(string) (hv.Driver, error) { return &hv.VBox{R: &hv.DryRunner{}, Bin: "VBoxManage"}, nil }}
	s := New(env, func() map[string]string { return map[string]string{} })
	call := func(method, path, body string) map[string]any {
		r := httptest.NewRequest(method, "http://127.0.0.1:1"+path, strings.NewReader(body))
		r.Header.Set("X-Token", s.Token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		var m map[string]any
		json.Unmarshal(w.Body.Bytes(), &m)
		return m
	}
	id, _ := call("POST", "/api/vms", `{"hypervisor":"virtualbox","vms":[{"name":"a","template":"debian-cli"}]}`)["job"].(string)
	if id == "" {
		t.Fatal("tâche non créée")
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(call("GET", "/api/job?id="+id, "")["progress"].(map[string]any)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("le téléchargement n'a pas démarré")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if call("POST", "/api/job/cancel?id="+id, "{}")["ok"] != "1" {
		t.Fatal("annulation refusée")
	}
	for {
		j := call("GET", "/api/job?id="+id, "")
		if j["done"] == true {
			if j["canceled"] != true {
				t.Fatalf("tâche terminée sans être marquée annulée : %v", j)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("la tâche ne s'est pas arrêtée")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.busy() {
		t.Fatal("le lanceur doit accepter une nouvelle création après l'annulation")
	}
}
