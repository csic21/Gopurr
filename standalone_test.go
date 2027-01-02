package main

import (
	"path/filepath"
	"testing"
)

func TestPackagedFrontend(t *testing.T) {
	for _, tc := range []struct{ os, exe, want string }{
		{"windows", "Program Files/Gopurr/nsh/assets/gopurr-desktop.exe", "Program Files/Gopurr/Gopurr.exe"},
		{"darwin", "Gopurr.app/Contents/Resources/nsh/assets/gopurr-desktop", "Gopurr.app/Contents/MacOS/Gopurr"},
		{"windows", "temp/gopurr-desktop.exe", ""},
		{"darwin", "temp/nsh/assets/gopurr-desktop", ""},
	} {
		got, err := packagedFrontend(tc.os, filepath.FromSlash(tc.exe))
		if got != filepath.FromSlash(tc.want) || (err != nil) != (tc.want == "") {
			t.Errorf("%s: %q %v", tc.exe, got, err)
		}
	}
}
