//go:build linux && cgo && standalone

package main

/*
#cgo pkg-config: gio-2.0
#include <gio/gio.h>
// Read the actual boolean on the session bus without starting a watcher.
static int tray_host_available(void) {
    GDBusConnection *bus = g_bus_get_sync(G_BUS_TYPE_SESSION, NULL, NULL);
    if (!bus) return 0;
    GVariant *reply = g_dbus_connection_call_sync(bus,
        "org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher",
        "org.freedesktop.DBus.Properties", "Get",
        g_variant_new("(ss)", "org.kde.StatusNotifierWatcher", "IsStatusNotifierHostRegistered"),
        G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NO_AUTO_START, 2000, NULL, NULL);
    g_object_unref(bus);
    if (!reply) return 0;
    GVariant *value;
    g_variant_get(reply, "(v)", &value);
    int available = g_variant_is_of_type(value, G_VARIANT_TYPE_BOOLEAN) && g_variant_get_boolean(value);
    g_variant_unref(value);
    g_variant_unref(reply);
    return available;
}
*/
import "C"

import (
	"gopurr/internal/applications"
)

func init() {
	standaloneApps = applications.DiscoverLinux
	standaloneTrayAvailable = func() bool { return C.tray_host_available() != 0 }
}
