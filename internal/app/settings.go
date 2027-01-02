package app

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"gopurr/internal/patch"
)

// settingsState holds pending network-change inputs used by NativeCall and
// network_settings_change.go.
type settingsState struct {
	mixedPortDraft string
	unifiedOn      bool
	tunStackPick   string
	networkBase    patch.Overrides
	networkError   string
	networkStatus  string
}

var settingsTunStacks = []string{"mixed", "system", "gvisor", "mips"}

func (a *App) resetNetworkDraft() {
	a.networkBase = a.ov
	a.mixedPortDraft = strconv.Itoa(a.mixedPort())
	a.lanOn, a.ipv6On = a.ov.AllowLAN, a.ov.IPv6
	a.unifiedOn = a.ov.Unified
	a.tunStackPick = a.ov.TunStack
	if a.tunStackPick == "" {
		a.tunStackPick = patch.DefaultTunStack(runtime.GOOS)
	}
}

func (a *App) networkSettingsDirty() bool {
	base := a.networkBase
	port := base.MixedPort
	if port <= 0 {
		port = 7890
	}
	stack := base.TunStack
	if stack == "" {
		stack = patch.DefaultTunStack(runtime.GOOS)
	}
	return strings.TrimSpace(a.mixedPortDraft) != strconv.Itoa(port) || a.lanOn != base.AllowLAN ||
		a.ipv6On != base.IPv6 || a.unifiedOn != base.Unified || a.tunStackPick != stack
}

func parseSettingsPort(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("%s", tr("混合端口须为 1–65535 的整数"))
		}
	}
	port, err := strconv.Atoi(s)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%s", tr("混合端口须为 1–65535 的整数"))
	}
	return port, nil
}
