package serveur

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"

	"vmfactory/launcher/internal/pve"
)

// Un Proxmox qui refuse (403, droit manquant d'un compte limité) répond : il est joignable. Seule l'absence de
// réponse le rend injoignable.
func TestServerReach(t *testing.T) {
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"data":null}`, http.StatusForbidden)
	}))
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.StartTLS()
	cfg := pve.Config{Name: "Essai", URL: ts.URL, Node: "pve", Pool: "p", TokenID: "user@pve!essai", TokenSecret: "x",
		Fingerprint: pve.Fingerprint(ts.Certificate().Raw)}
	if ok, v := serverReach(pve.New(cfg), nil); !ok || v != "" {
		t.Errorf("403 : joignable=%v version=%q, attendu joignable sans version", ok, v)
	}
	ts.Close()
	if ok, _ := serverReach(pve.New(cfg), nil); ok {
		t.Error("serveur arrêté vu joignable")
	}
	if ok, v := serverReach(pve.New(cfg), &pve.NodeStatus{Version: "9.2.32"}); !ok || v != "9.2.32" {
		t.Errorf("état du nœud lu : %v %q", ok, v)
	}
}
