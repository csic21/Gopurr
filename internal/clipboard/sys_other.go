//go:build (!darwin && !windows) || ios

package clipboard

func NewSystemClipboard() SystemClipboard {
	return noopSystem{}
}
