package isogen

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// readRoot relit l'ISO "à la main" : descripteur -> répertoire racine -> fichiers.
func readRoot(t *testing.T, iso []byte, desc int) map[string][]byte {
	t.Helper()
	d := iso[desc*sector : (desc+1)*sector]
	if string(d[1:6]) != "CD001" {
		t.Fatalf("signature CD001 absente")
	}
	rootLBA := binary.LittleEndian.Uint32(d[158:])
	rootLen := binary.LittleEndian.Uint32(d[166:])
	dir := iso[int(rootLBA)*sector : int(rootLBA)*sector+int(rootLen)]
	out := map[string][]byte{}
	for off := 0; off < len(dir); {
		l := int(dir[off])
		if l == 0 {
			off = (off/sector + 1) * sector
			continue
		}
		idLen := int(dir[off+32])
		id := dir[off+33 : off+33+idLen]
		lba := binary.LittleEndian.Uint32(dir[off+2:])
		size := binary.LittleEndian.Uint32(dir[off+10:])
		if !(idLen == 1 && (id[0] == 0 || id[0] == 1)) {
			name := string(id)
			if desc == 17 { // Joliet : UTF-16BE
				var r []rune
				for i := 0; i+1 < len(id); i += 2 {
					r = append(r, rune(binary.BigEndian.Uint16(id[i:])))
				}
				name = string(r)
			}
			out[name] = iso[int(lba)*sector : int(lba)*sector+int(size)]
		}
		off += l
	}
	return out
}

func TestBuildRoundTrip(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 5000)
	iso := Build("LABCFG", []File{
		{"lab.json", []byte(`{"hostname":"srv1"}`)},
		{"config.xml", big},
		{"setup.ps1", []byte("Write-Host ok")},
	})
	if len(iso)%sector != 0 {
		t.Fatal("taille non multiple de 2048")
	}
	if string(iso[16*sector+40:16*sector+46]) != "LABCFG" {
		t.Fatal("label PVD incorrect")
	}
	j := readRoot(t, iso, 17)
	if string(j["lab.json"]) != `{"hostname":"srv1"}` || !bytes.Equal(j["config.xml"], big) {
		t.Fatalf("Joliet: contenu incorrect: %v", len(j))
	}
	p := readRoot(t, iso, 16)
	if string(p["LAB.JSO;1"]) == "" && string(p["LAB.JSON;1"]) == "" {
		t.Logf("noms ISO: %v", keys(p))
	}
	if len(p) != 3 {
		t.Fatalf("attendu 3 fichiers ISO, obtenu %d", len(p))
	}
}

func keys(m map[string][]byte) []string {
	var k []string
	for n := range m {
		k = append(k, n)
	}
	return k
}
