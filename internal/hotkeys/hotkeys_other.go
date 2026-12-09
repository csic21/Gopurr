//go:build !darwin

package hotkeys

func newBackend() *backend { return &backend{} }

func (b *backend) Register(string, func()) error { return errUnsupported }

func (b *backend) Unregister(string) {}
