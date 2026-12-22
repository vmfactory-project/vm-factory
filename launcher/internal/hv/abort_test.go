package hv

import (
	"runtime"
	"testing"
	"time"
)

// « Tout arrêter » : une commande longue de l'hyperviseur (copie d'un disque…) est interrompue tout de suite.
func TestAbortRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("commande sleep absente")
	}
	done := make(chan error, 1)
	go func() { _, err := ExecRunner{}.Run("sleep", "30"); done <- err }()
	time.Sleep(300 * time.Millisecond)
	AbortRunning()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("la commande interrompue doit renvoyer une erreur")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("commande non interrompue")
	}
	if _, err := (ExecRunner{}).Run("true"); err != nil { // les commandes suivantes fonctionnent normalement
		t.Fatal(err)
	}
}
