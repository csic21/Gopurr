package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestResolveLaunch(t *testing.T) {
	dir := filepath.FromSlash("/opt/Gopurr")
	backend := filepath.Join(dir, "nsh", "assets", "gopurr-desktop.exe")
	ui := filepath.Join(dir, "GopurrUI.exe")

	cases := []struct {
		name     string
		exe      string
		args     []string
		want     string
		wantArgs []string
		wantWait bool
		wantErr  bool
	}{
		{name: "interactive empty", exe: "Gopurr.exe", args: nil, want: ui, wantArgs: nil, wantWait: false},
		{name: "interactive lowercase exe", exe: "gopurr.exe", args: []string{"gopurr://import"}, want: ui, wantArgs: []string{"gopurr://import"}, wantWait: false},
		{name: "interactive clash scheme", exe: "Gopurr.exe", args: []string{"clash://install-config?url=x"}, want: ui, wantArgs: []string{"clash://install-config?url=x"}, wantWait: false},
		{name: "interactive autostart", exe: "Gopurr.exe", args: []string{"--autostart"}, want: ui, wantArgs: []string{"--autostart"}, wantWait: false},
		{name: "interactive home", exe: "Gopurr.exe", args: []string{"--gopurr-home", "C:\\data"}, want: ui, wantArgs: []string{"--gopurr-home", "C:\\data"}, wantWait: false},
		{name: "interactive page", exe: "Gopurr.exe", args: []string{"--gopurr-page", "proxies"}, want: ui, wantArgs: []string{"--gopurr-page", "proxies"}, wantWait: false},
		{name: "native quit", exe: "Gopurr.exe", args: []string{"--native-quit"}, want: backend, wantArgs: []string{"--native-activate", "--native-quit"}, wantWait: true},
		{name: "version", exe: "Gopurr.exe", args: []string{"--version"}, want: backend, wantArgs: []string{"--version"}, wantWait: true},
		{name: "core", exe: "Gopurr.exe", args: []string{"--core", "--config", "a"}, want: backend, wantArgs: []string{"--core", "--config", "a"}, wantWait: true},
		{name: "mcp", exe: "Gopurr.exe", args: []string{"--mcp"}, want: backend, wantArgs: []string{"--mcp"}, wantWait: true},
		{name: "native backend", exe: "Gopurr.exe", args: []string{"--native-backend", "--stdio"}, want: backend, wantArgs: []string{"--native-backend", "--stdio"}, wantWait: true},
		{name: "native activate", exe: "Gopurr.exe", args: []string{"--native-activate", "--native-quit"}, want: backend, wantArgs: []string{"--native-activate", "--native-quit"}, wantWait: true},
		{name: "windows service", exe: "Gopurr.exe", args: []string{"--windows-service", "C:\\data"}, want: backend, wantArgs: []string{"--windows-service", "C:\\data"}, wantWait: true},
		{name: "service prefix", exe: "Gopurr.exe", args: []string{"--service-install"}, want: backend, wantArgs: []string{"--service-install"}, wantWait: true},
		{name: "sysproxy prefix", exe: "Gopurr.exe", args: []string{"--sysproxy-watch-windows"}, want: backend, wantArgs: []string{"--sysproxy-watch-windows"}, wantWait: true},
		{name: "compat desktop forwards", exe: "gopurr-desktop.exe", args: []string{"--mcp"}, want: backend, wantArgs: []string{"--mcp"}, wantWait: true},
		{name: "compat desktop requires args", exe: "gopurr-desktop.exe", args: nil, wantErr: true},
		{name: "unknown exe", exe: "other.exe", args: nil, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, gotArgs, gotWait, err := resolveLaunch(tc.exe, dir, tc.args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if got != tc.want || !reflect.DeepEqual(gotArgs, tc.wantArgs) || gotWait != tc.wantWait {
				t.Fatalf("got (%q, %v, wait=%v), want (%q, %v, wait=%v)", got, gotArgs, gotWait, tc.want, tc.wantArgs, tc.wantWait)
			}
		})
	}
}
