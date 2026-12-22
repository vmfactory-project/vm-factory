package serveur

import "testing"

// TestPatchResult : lecture du journal de labinit.sh, dont une réponse vide (script illisible sur le CD).
func TestPatchResult(t *testing.T) {
	const h = "2026-12-22 09:20:00 Modification X : serveur et relais DHCP\n2026-12-22 09:20:01 "
	for _, c := range []struct {
		log       string
		ok, found bool
	}{{h + "  OK : relais DHCP retire\n", true, true}, {h + "  OK :  \n", false, true}, {h + "  OK :", false, true},
		{h + "  ECHEC (1) : refus\n", false, true}, {h, false, false}, {"", false, false}} {
		if ok, msg, found := patchResult(c.log, "X"); ok != c.ok || found != c.found || (found && msg == "") {
			t.Fatalf("%q : ok=%v found=%v msg=%q", c.log, ok, found, msg)
		}
	}
}
