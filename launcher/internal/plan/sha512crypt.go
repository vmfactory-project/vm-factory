package plan

import (
	"crypto/rand"
	"crypto/sha512"
)

// Mot de passe admin de pfSense chiffré par le lanceur lui-même (format crypt SHA-512, « $6$sel$… »), que pfSense
// vérifie avec crypt() (champ <sha512-hash>). Avant, l'agent de pfSense le calculait avec PHP au premier démarrage ;
// sous pfSense 2.9 le résultat ne correspondait plus au mot de passe envoyé. Calculé ici, il ne dépend plus ni de
// l'agent ni de la version de PHP de l'image.

const cryptB64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// sha512Crypt : algorithme « SHA-crypt » d'Ulrich Drepper (glibc, FreeBSD, PHP crypt()), 5000 tours.
func sha512Crypt(password, salt string) string {
	if len(salt) > 16 {
		salt = salt[:16]
	}
	p, s := []byte(password), []byte(salt)
	b := sha512.New()
	b.Write(p)
	b.Write(s)
	b.Write(p)
	bSum := b.Sum(nil)
	a := sha512.New()
	a.Write(p)
	a.Write(s)
	for i := len(p); i > 0; i -= 64 {
		if i > 64 {
			a.Write(bSum)
		} else {
			a.Write(bSum[:i])
		}
	}
	for i := len(p); i > 0; i >>= 1 {
		if i&1 != 0 {
			a.Write(bSum)
		} else {
			a.Write(p)
		}
	}
	aSum := a.Sum(nil)
	dp := sha512.New()
	for range p {
		dp.Write(p)
	}
	dpSum := dp.Sum(nil)
	P := make([]byte, 0, len(p))
	for i := len(p); i > 0; i -= 64 {
		if i > 64 {
			P = append(P, dpSum...)
		} else {
			P = append(P, dpSum[:i]...)
		}
	}
	ds := sha512.New()
	for i := 0; i < 16+int(aSum[0]); i++ {
		ds.Write(s)
	}
	dsSum := ds.Sum(nil)
	S := make([]byte, 0, len(s))
	for i := len(s); i > 0; i -= 64 {
		if i > 64 {
			S = append(S, dsSum...)
		} else {
			S = append(S, dsSum[:i]...)
		}
	}
	c := aSum
	for r := 0; r < 5000; r++ {
		h := sha512.New()
		if r&1 != 0 {
			h.Write(P)
		} else {
			h.Write(c)
		}
		if r%3 != 0 {
			h.Write(S)
		}
		if r%7 != 0 {
			h.Write(P)
		}
		if r&1 != 0 {
			h.Write(c)
		} else {
			h.Write(P)
		}
		c = h.Sum(nil)
	}
	out := []byte("$6$" + salt + "$")
	enc := func(b2, b1, b0 byte, n int) {
		w := uint(b2)<<16 | uint(b1)<<8 | uint(b0)
		for ; n > 0; n-- {
			out = append(out, cryptB64[w&0x3f])
			w >>= 6
		}
	}
	order := [][3]int{{0, 21, 42}, {22, 43, 1}, {44, 2, 23}, {3, 24, 45}, {25, 46, 4}, {47, 5, 26}, {6, 27, 48}, {28, 49, 7}, {50, 8, 29},
		{9, 30, 51}, {31, 52, 10}, {53, 11, 32}, {12, 33, 54}, {34, 55, 13}, {56, 14, 35}, {15, 36, 57}, {37, 58, 16}, {59, 17, 38},
		{18, 39, 60}, {40, 61, 19}, {62, 20, 41}}
	for _, o := range order {
		enc(c[o[0]], c[o[1]], c[o[2]], 4)
	}
	enc(0, 0, c[63], 2)
	return string(out)
}

// newSalt : 16 caractères aléatoires de l'alphabet de crypt.
func newSalt() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = cryptB64[int(b[i])%64]
	}
	return string(b)
}
