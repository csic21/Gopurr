package app

import (
	"sync"

	ui "gopurr/internal/appui"
	"gopurr/internal/brand"
)

var (
	brandLogoOnce sync.Once
	brandLogoData *ui.Bitmap
)

// loadBrandLogo decodes the sidebar PNG lazily so headless modes (--core,
// --mcp, --native-backend) do not allocate bitmap memory at startup.
func loadBrandLogo() *ui.Bitmap {
	brandLogoOnce.Do(func() {
		bitmap, err := ui.DecodeBitmap(brand.SidebarPNG)
		if err != nil {
			panic("invalid embedded Gopurr logo: " + err.Error())
		}
		brandLogoData = bitmap
	})
	return brandLogoData
}
