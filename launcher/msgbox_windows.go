//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
)

// showError affiche une boîte de message Windows : la console étant cachée, c'est le seul moyen
// de montrer une erreur de démarrage à l'utilisateur.
func showError(title, msg string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(msg)
	_, _, _ = user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10) // MB_ICONERROR
}

// hideOwnConsole fait disparaître la console quand elle a été ouverte pour le lanceur seul (double-clic sur le .exe).
// Lancé depuis une invite de commandes, le lanceur la partage avec elle : on la laisse visible.
// Windows 11 ouvre souvent la console dans le Terminal Windows, dont la fenêtre ne se cache pas : le lanceur se relance
// alors lui-même sans console (CREATE_NO_WINDOW) et la première instance se termine, ce qui ferme la fenêtre.
// (Programme console plutôt que programme « graphique » : ce dernier est souvent pris à tort pour un virus.)
func hideOwnConsole() bool {
	if os.Getenv("VMF_NO_CONSOLE") == "1" { // instance relancée sans console
		return true
	}
	var ids [2]uint32
	n, _, _ := kernel32.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&ids[0])), 2)
	if n != 1 {
		return false
	}
	if exe, err := os.Executable(); err == nil {
		cmd := exec.Command(exe, os.Args[1:]...)
		cmd.Env = append(os.Environ(), "VMF_NO_CONSOLE=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000 | 0x00000200} // CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP
		if cmd.Start() == nil {
			os.Exit(0)
		}
	}
	// relance impossible : on cache au moins la fenêtre de console classique
	h, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	if h == 0 {
		return false
	}
	_, _, _ = user32.NewProc("ShowWindow").Call(h, 0) // SW_HIDE
	return true
}
