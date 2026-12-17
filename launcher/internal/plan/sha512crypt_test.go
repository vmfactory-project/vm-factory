package plan

import "testing"

func TestSha512Crypt(t *testing.T) {
	// valeurs de référence : openssl passwd -6 -salt … et PHP crypt()
	cases := map[[2]string]string{
		{"azerty", "abcdefgh"}:          "$6$abcdefgh$WtsXlNeDxcq3RHpwIVBtIsWkkD07LxqmjDuSYZQ45IXlT4r/o/mOefzAt.15Xkkw15f.YgzEGe30KL0xg9pt0.",
		{"P@ssw0rd", "iDW6w36zJbsUYzM"}: "$6$iDW6w36zJbsUYzM$FnhdcMTYPIMI8oMaUKvIPrzefYkLtyD5UzC7tYhlqZjQfqi3PNiG8DlOeb8yBGn5rs7EQL/glI3bPtI3aeQf5.",
		{"pfsense", "pqenierqVEpbVCJ"}:  "$6$pqenierqVEpbVCJ$s4l1pmvotKW.YNEkO0WwvyLZyNFog28bNZJWV5Li6Jj7qPIAQLrSOp7l4OZmbL2GrlD2Cp4zdU3VYnJ9vS2.u/",
		{"un mot de passe beaucoup plus long que soixante-quatre caractères pour tester les blocs !!", "k4fVSlXB8UvtcNG"}: "$6$k4fVSlXB8UvtcNG$LOTF5iIBwZh0/GslI.5WtcxV5mwXL6JEZqLuzIXf0j5L1Y.QDhmD6PnAepbaZYVR8bkYK7XUTmPp7ixIsTrNO1",
	}
	for in, want := range cases {
		if got := sha512Crypt(in[0], in[1]); got != want {
			t.Errorf("sha512Crypt(%q, %q) = %s, attendu %s", in[0], in[1], got, want)
		}
	}
}
