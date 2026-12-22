package app

import (
	"embed"
	"sync"

	ui "gopurr/internal/appui"
)

// Lucide's 24-unit grid and two-unit stroke are shared by navigation,
// status and action icons. Keep upstream artwork and its license together.
//
//go:embed icons/*.svg
var iconFiles embed.FS

var (
	iconsOnce    sync.Once
	iconOverview *ui.SVG
	iconSubs     *ui.SVG
	iconProxies  *ui.SVG
	iconConns    *ui.SVG
	iconRules    *ui.SVG
	iconLogs     *ui.SVG
	iconSettings *ui.SVG
	iconSearch   *ui.SVG
	iconDown     *ui.SVG
	iconUp       *ui.SVG
	iconActivity *ui.SVG
	iconShield   *ui.SVG
	iconNetwork  *ui.SVG
	iconCheck    *ui.SVG
	iconCircle   *ui.SVG
	iconClose    *ui.SVG
	iconRefresh  *ui.SVG
	iconFile     *ui.SVG
	iconSidebar  *ui.SVG
	iconChevron  *ui.SVG
)

// ensureUIIcons parses embedded Lucide SVGs lazily so headless modes
// (--core, --mcp, --native-backend) pay zero startup CPU or memory.
func ensureUIIcons() {
	iconsOnce.Do(func() {
		iconOverview = mustIcon("layout-dashboard")
		iconSubs = mustIcon("layers-2")
		iconProxies = mustIcon("globe")
		iconConns = mustIcon("cable")
		iconRules = mustIcon("list-filter")
		iconLogs = mustIcon("square-terminal")
		iconSettings = mustIcon("settings-2")
		iconSearch = mustIcon("search")
		iconDown = mustIcon("arrow-down-left")
		iconUp = mustIcon("arrow-up-right")
		iconActivity = mustIcon("activity")
		iconShield = mustIcon("shield-check")
		iconNetwork = mustIcon("network")
		iconCheck = mustIcon("circle-check")
		iconCircle = mustIcon("circle")
		iconClose = mustIcon("x")
		iconRefresh = mustIcon("refresh-cw")
		iconFile = mustIcon("file-text")
		iconSidebar = mustIcon("panel-left")
		iconChevron = mustIcon("chevron-right")
	})
}

func lazyIcon(slot **ui.SVG) func() *ui.SVG {
	return func() *ui.SVG {
		ensureUIIcons()
		return *slot
	}
}

func mustIcon(name string) *ui.SVG {
	data, err := iconFiles.ReadFile("icons/" + name + ".svg")
	if err != nil {
		panic(err)
	}
	return ui.MustParseSVG(data)
}

// iconButton preserves native keyboard handling and focus rings. Repeated
// row actions remain visible without dominating the contents of a list.
func iconButton(c *ui.Context, icon *ui.SVG, label string) ui.Element {
	pal := paletteFor(c)
	b := ui.ButtonBase(c).Size(30, 30).Radius(7).Label(label).Tooltip(label)
	bg, fg := ui.Transparent, pal.Muted
	if !b.IsDisabled() {
		if b.Pressed() {
			bg, fg = pal.Selected, pal.Accent
		} else if b.Hovered() || b.FocusVisible() {
			bg, fg = pal.Hover, pal.Text
		}
	}
	return b.Background(bg).Transition(colorMotion()).Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg).Role(ui.RoleNone)
	})
}
