//go:build android

package mesh

import "github.com/metacubex/tailscale/net/netmon"

func updatePlatformNetwork(interfaceName, gateway string) {
	netmon.UpdateLastKnownDefaultRouteInterface(interfaceName)
	netmon.UpdateLastKnownDefaultGateway(gateway)
}
