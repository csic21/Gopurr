//go:build (!darwin && !windows) || ios

package clipboard

func NewSystemClipboard() SystemClipboard {
	return noopSystem{}
}

// WriteSensitiveText writes concealed/transient clipboard text on desktop
// platforms so local secrets are never synced to mesh peers.
func WriteSensitiveText(string) error {
	return ErrUnsupported
}
