package plan

import (
	"strings"
	"testing"
)

// TestPatchLeavesCD : lancé depuis le CD, le script se relance depuis le disque avant de démarrer un service (sinon
// le service garde le CD ouvert et la modification suivante n'est jamais lue).
func TestPatchLeavesCD(t *testing.T) {
	s := string(phpPatch("essai", "\techo \"ok\";"))
	copyAt, conf := strings.Index(s, `copy(__FILE__, $run)`), strings.Index(s, `require_once("config.inc")`)
	if copyAt < 0 || conf < copyAt || !strings.Contains(s, "3>&-") || !strings.HasSuffix(s, "exit(0);\n") {
		t.Fatalf("script exécuté depuis le CD :\n%s", s)
	}
}
