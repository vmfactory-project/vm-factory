// Outil de debug : écrit un CD de config d'exemple (isodump out.iso fichier...)
package main

import (
	"os"
	"path/filepath"

	"vmfactory/launcher/internal/isogen"
)

func main() {
	var fs []isogen.File
	for _, p := range os.Args[2:] {
		b, err := os.ReadFile(p)
		if err != nil {
			panic(err)
		}
		fs = append(fs, isogen.File{Name: filepath.Base(p), Data: b})
	}
	if err := os.WriteFile(os.Args[1], isogen.Build("LABCFG", fs), 0o644); err != nil {
		panic(err)
	}
}
