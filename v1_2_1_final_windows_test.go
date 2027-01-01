//go:build windows

package main

import "testing"

func TestFinalWindowsReservedNames(t *testing.T) {
	reserved := []string{"CON", "con", "Con.txt", "NUL.zip", "aux.tar.gz", "PRN", "COM1", "com9.log", "LPT1.EXE", "lpt9", "COM¹.zip", "LPT².txt", "CON .zip", "NUL.unknown", "CONOUT$", "CONOUT$.txt", "conin$.log"}
	for _, name := range reserved {
		if !windowsReservedName(name) {
			t.Fatalf("windowsReservedName(%q)=false", name)
		}
		if validResourceName(name) == nil {
			t.Fatalf("validResourceName accepted reserved name %q", name)
		}
	}
	for _, name := range []string{"console.zip", "COM10.zip", "LPT0.log", "auxiliary.txt", "null.tar.gz", "printer.exe", "CONIN.txt", "console$.txt"} {
		if validResourceName(name) != nil {
			t.Fatalf("validResourceName rejected safe name %q", name)
		}
	}
}
