// Package isogen écrit un ISO9660 minimal (niveau 1 + Joliet) en mémoire.
// Sert à fabriquer le "CD de configuration" (label LABCFG) lu par les agents
// des VM au premier démarrage. Aucun outil externe n'est nécessaire (important sous Windows).
package isogen

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

const sector = 2048

// File est un fichier à placer à la racine du CD.
type File struct {
	Name string
	Data []byte
}

func pad(b []byte, n int) []byte {
	if len(b)%n == 0 {
		return b
	}
	return append(b, make([]byte, n-len(b)%n)...)
}

func both32(v uint32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b[0:], v)
	binary.BigEndian.PutUint32(b[4:], v)
	return b
}

func both16(v uint16) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint16(b[0:], v)
	binary.BigEndian.PutUint16(b[2:], v)
	return b
}

func dirTime(t time.Time) []byte {
	t = t.UTC()
	return []byte{byte(t.Year() - 1900), byte(t.Month()), byte(t.Day()), byte(t.Hour()), byte(t.Minute()), byte(t.Second()), 0}
}

func volTime(t time.Time) []byte {
	return []byte(t.UTC().Format("20060102150405") + "00\x00")
}

// dirRecord construit un enregistrement de répertoire.
func dirRecord(id []byte, lba, size uint32, isDir bool, t time.Time) []byte {
	l := 33 + len(id)
	if l%2 == 1 {
		l++
	}
	r := make([]byte, l)
	r[0] = byte(l)
	copy(r[2:], both32(lba))
	copy(r[10:], both32(size))
	copy(r[18:], dirTime(t))
	if isDir {
		r[25] = 2
	}
	copy(r[28:], both16(1))
	r[32] = byte(len(id))
	copy(r[33:], id)
	return r
}

func dirBlock(self, parent uint32, selfSize uint32, entries [][]byte, t time.Time) []byte {
	var b bytes.Buffer
	b.Write(dirRecord([]byte{0}, self, selfSize, true, t))
	b.Write(dirRecord([]byte{1}, parent, selfSize, true, t))
	for _, e := range entries {
		// un enregistrement ne doit pas chevaucher une frontière de secteur
		if b.Len()%sector+len(e) > sector {
			b.Write(make([]byte, sector-b.Len()%sector))
		}
		b.Write(e)
	}
	return pad(b.Bytes(), sector)
}

func isoName(n string) string {
	n = strings.ToUpper(n)
	base, ext := n, ""
	if i := strings.LastIndex(n, "."); i >= 0 {
		base, ext = n[:i], n[i+1:]
	}
	clean := func(s string, max int) string {
		var o []rune
		for _, r := range s {
			if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
				o = append(o, r)
			} else {
				o = append(o, '_')
			}
		}
		if len(o) > max {
			o = o[:max]
		}
		return string(o)
	}
	return clean(base, 8) + "." + clean(ext, 3) + ";1"
}

func jolietName(n string) []byte {
	u := utf16.Encode([]rune(n))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.BigEndian.PutUint16(b[2*i:], c)
	}
	return b
}

func pathTable(rootLBA uint32, bigEndian bool) []byte {
	b := make([]byte, 10)
	b[0] = 1
	if bigEndian {
		binary.BigEndian.PutUint32(b[2:], rootLBA)
		binary.BigEndian.PutUint16(b[6:], 1)
	} else {
		binary.LittleEndian.PutUint32(b[2:], rootLBA)
		binary.LittleEndian.PutUint16(b[6:], 1)
	}
	return b
}

func descriptor(typ byte, joliet bool, label string, total, pathSize, pathL, pathM, rootLBA, rootSize uint32, t time.Time) []byte {
	d := make([]byte, sector)
	d[0] = typ
	copy(d[1:], "CD001")
	d[6] = 1
	fill := func(off, n int, s []byte) {
		for i := 0; i < n; i++ {
			d[off+i] = ' '
		}
		copy(d[off:], s)
	}
	if joliet {
		d[0] = 2
		d[88], d[89], d[90] = 0x25, 0x2F, 0x45
		sp := func(off, n int, s string) {
			for i := 0; i < n; i += 2 {
				d[off+i], d[off+i+1] = 0, ' '
			}
			copy(d[off:], jolietName(s))
		}
		sp(8, 32, "")
		sp(40, 32, label)
		sp(318, 128, "")
		sp(446, 128, "")
		sp(574, 128, "")
		sp(702, 128, "")
	} else {
		fill(8, 32, nil)
		fill(40, 32, []byte(label))
		fill(318, 128, nil)
		fill(446, 128, nil)
		fill(574, 128, nil)
		fill(702, 128, nil)
	}
	copy(d[80:], both32(total))
	copy(d[120:], both16(1))
	copy(d[124:], both16(1))
	copy(d[128:], both16(sector))
	copy(d[132:], both32(pathSize))
	binary.LittleEndian.PutUint32(d[140:], pathL)
	binary.BigEndian.PutUint32(d[148:], pathM)
	copy(d[156:], dirRecord([]byte{0}, rootLBA, rootSize, true, t)[:34])
	d[156] = 34
	for _, off := range []int{813, 830, 847, 864} {
		copy(d[off:], volTime(t))
	}
	copy(d[881:], "\x00")
	d[881] = 1
	return d
}

// Build retourne le contenu complet de l'ISO. label : 11 caractères max conseillés (ex. LABCFG).
func Build(label string, files []File) []byte {
	t := time.Now()
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })

	// Disposition : 0-15 système, 16 PVD, 17 SVD Joliet, 18 terminateur,
	// 19 pathL, 20 pathM, 21 pathL J, 22 pathM J, 23 root ISO, 24 root Joliet, 25.. données
	const (
		lPVD, lSVD, lEnd     = 16, 17, 18
		lPL, lPM, lJPL, lJPM = 19, 20, 21, 22
		lRoot, lJRoot        = 23, 24
		lData                = 25
	)
	lba := uint32(lData)
	var isoEntries, jolEntries [][]byte
	var data bytes.Buffer
	sorted := append([]File(nil), files...)
	// ISO9660 impose l'ordre alphabétique des identifiants
	sort.Slice(sorted, func(i, j int) bool { return isoName(sorted[i].Name) < isoName(sorted[j].Name) })
	var layout []uint32
	for _, f := range sorted {
		layout = append(layout, lba)
		data.Write(pad(append([]byte(nil), f.Data...), sector))
		if len(f.Data) == 0 {
			data.Write(make([]byte, 0))
		}
		n := uint32((len(f.Data) + sector - 1) / sector)
		lba += n
	}
	total := lba
	for i, f := range sorted {
		isoEntries = append(isoEntries, dirRecord([]byte(isoName(f.Name)), layout[i], uint32(len(f.Data)), false, t))
	}
	jsorted := append([]File(nil), sorted...)
	sort.Slice(jsorted, func(i, j int) bool { return string(jolietName(jsorted[i].Name)) < string(jolietName(jsorted[j].Name)) })
	for _, f := range jsorted {
		var at uint32
		for i, g := range sorted {
			if g.Name == f.Name {
				at = layout[i]
			}
		}
		jolEntries = append(jolEntries, dirRecord(jolietName(f.Name), at, uint32(len(f.Data)), false, t))
	}
	rootISO := dirBlock(lRoot, lRoot, sector, isoEntries, t)
	rootJol := dirBlock(lJRoot, lJRoot, sector, jolEntries, t)

	if len(rootISO) > sector || len(rootJol) > sector {
		panic("isogen: trop de fichiers (max ~25)")
	}
	var out bytes.Buffer
	out.Write(make([]byte, 16*sector))
	out.Write(descriptor(1, false, label, total, 10, lPL, lPM, lRoot, uint32(len(rootISO)), t))
	out.Write(descriptor(2, true, label, total, 10, lJPL, lJPM, lJRoot, uint32(len(rootJol)), t))
	term := make([]byte, sector)
	term[0] = 255
	copy(term[1:], "CD001")
	term[6] = 1
	out.Write(term)
	out.Write(pad(pathTable(lRoot, false), sector))
	out.Write(pad(pathTable(lRoot, true), sector))
	out.Write(pad(pathTable(lJRoot, false), sector))
	out.Write(pad(pathTable(lJRoot, true), sector))
	out.Write(rootISO)
	out.Write(rootJol)
	out.Write(data.Bytes())
	_ = fmt.Sprint
	return out.Bytes()
}

// BuildSized : comme Build, complété par des zéros jusqu'à size octets (sans effet si le CD est déjà plus gros).
// Sert aux CD échangés dans le lecteur d'une VM allumée : FreeBSD garde un moment la taille du CD précédent ; avec
// des CD de tailles différentes, il lit hors du disque (« Logical block address out of range ») ou refuse de lire la
// fin du nouveau CD.
func BuildSized(label string, files []File, size int) []byte {
	b := Build(label, files)
	if len(b) < size {
		b = append(b, make([]byte, size-len(b))...)
	}
	return b
}
