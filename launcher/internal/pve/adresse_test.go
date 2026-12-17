package pve

import "testing"

// Une adresse sans port vise le 8006 partout (empreinte ET connexion) : sans cela, la connexion partait sur le 443.
func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://192.0.2.10":           "https://192.0.2.10:8006",
		" https://192.0.2.10/ ":        "https://192.0.2.10:8006",
		"https://192.0.2.10:8006":      "https://192.0.2.10:8006",
		"https://pve.vmf.internal":     "https://pve.vmf.internal:8006",
		"https://pve.vmf.internal:443": "https://pve.vmf.internal:443",
		"https://[2001:db8::1]":        "https://[2001:db8::1]:8006",
		"http://192.0.2.10":            "http://192.0.2.10",
		"192.0.2.10":                   "192.0.2.10",
	} {
		if got := NormalizeURL(in); got != want {
			t.Errorf("NormalizeURL(%q) = %q, attendu %q", in, got, want)
		}
	}
}
