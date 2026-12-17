package hv

import (
	"errors"
	"testing"
)

// Erreurs de verrou passagères de VirtualBox : réessayées par vmRetry ; les autres erreurs ne le sont pas.
func TestVboxLocked(t *testing.T) {
	cases := map[string]bool{
		"VBoxManage: error: The machine 'vmf-x' is already locked by a session (or being locked or unlocked)":                   true,
		"VBoxManage: error: Details: code VBOX_E_INVALID_OBJECT_STATE (0x80bb0007)":                                             true,
		"VBoxManage: error: The machine 'vmf-debiangui1' was unlocked unexpectedly while attempting to share its session":       true,
		"VBoxManage: error: Details: code VBOX_E_INVALID_SESSION_STATE (0x80bb000b), component MachineWrap, interface IMachine": true,
		"VBoxManage: error: Could not find a registered machine named 'vmf-x'":                                                  false,
	}
	for msg, want := range cases {
		if got := vboxLocked(errors.New(msg)); got != want {
			t.Errorf("vboxLocked(%q) = %v, attendu %v", msg, got, want)
		}
	}
}
