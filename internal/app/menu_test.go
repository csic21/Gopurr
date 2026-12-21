package app

import "testing"

func TestApplicationMenuLeavesUpdatesToNSH(t *testing.T) {
	a, _ := newSettingsTestApp(t, nil)
	menu := a.ApplicationMenu(func() {})
	if item := menu.ItemByID("check-updates"); item != nil {
		t.Fatal("legacy Go update menu item remains")
	}
	submenu := menu.Items()[0].Submenu
	if len(submenu) < 2 || submenu[0].Role != RoleAbout || submenu[len(submenu)-1].Role != RoleQuit {
		t.Fatalf("application menu structure changed: %+v", submenu)
	}
}
