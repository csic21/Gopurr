package clipboard

import (
	"context"
	"errors"
	"net"
	"time"

	"gopurr/internal/mesh"
)

const (
	KindText  = "text"
	KindImage = "image"
	KindFile  = "file"

	MIMEText  = "text/plain; charset=utf-8"
	MIMEImage = "image/png"
	MIMEFile  = "application/octet-stream"

	MaxTextBytes         = 1 << 20   // 1 MiB
	MaxImageBytes        = 10 << 20  // 10 MiB
	MaxFileBytes   int64 = 500 << 20 // 500 MiB
	MaxImageDim          = 8192
	MaxImagePixels       = 33_554_432 // 32M pixels (~128 MiB RGBA cap)

	PendingTTL     = 60 * time.Second
	FileOfferTTL   = 10 * time.Minute
	AntiEchoWindow = 3 * time.Second
)

var (
	ErrSensitive   = errors.New("sensitive clipboard content skipped")
	ErrUnsupported = errors.New("clipboard format is not supported")
	ErrEmpty       = errors.New("clipboard is empty")
)

// Payload represents an in-memory clipboard item or a local file reference.
// Callers must call Zero() promptly after encryption or OS writeback.
type Payload struct {
	Kind     string
	MIME     string
	Data     []byte
	SHA256   [32]byte
	FilePath string
	FileName string
	FileSize int64
}

func (p *Payload) Zero() {
	if p == nil {
		return
	}
	clear(p.Data)
	p.Data = nil
	clear(p.SHA256[:])
}

type TrustedPeer struct {
	DeviceID     string    `json:"deviceId"`
	Name         string    `json:"name"`
	PublicKey    []byte    `json:"publicKey,omitempty"`
	AllowSend    bool      `json:"allowSend"`
	AllowReceive bool      `json:"allowReceive"`
	PairedAt     time.Time `json:"pairedAt,omitempty"`
}

type PeerView struct {
	DeviceID     string `json:"deviceId"`
	Name         string `json:"name"`
	Online       bool   `json:"online"`
	Blocked      bool   `json:"blocked"`
	AllowSend    bool   `json:"allowSend"`
	AllowReceive bool   `json:"allowReceive"`
}

// Status exposes current clipboard sharing state without any history list or
// payload preview.
type Status struct {
	Enabled         bool             `json:"enabled"`
	AutoSend        bool             `json:"autoSend"`
	SupportsWatch   bool             `json:"supportsWatch"`
	MeshRunning     bool             `json:"meshRunning"`
	SelfDeviceID    string           `json:"selfDeviceId,omitempty"`
	SelfFingerprint string           `json:"selfFingerprint,omitempty"`
	Peers           []PeerView       `json:"peers"`
	LastActivity    string           `json:"lastActivity,omitempty"`
	Error           string           `json:"error,omitempty"`
	PendingFile     *PendingIncoming `json:"pendingFile,omitempty"`
}

// PendingIncoming holds metadata (never content) for a single incoming item
// awaiting explicit user confirmation on platforms like Android or lazy file paste.
type PendingIncoming struct {
	Token        string    `json:"token"`
	FromDeviceID string    `json:"fromDeviceId"`
	FromDevice   string    `json:"fromDevice"`
	Kind         string    `json:"kind"`
	Size         int64     `json:"size"`
	FileName     string    `json:"fileName,omitempty"`
	MIME         string    `json:"mime,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt"`
	Ready        bool      `json:"ready,omitempty"`
}

// FileProgress reports active or recently completed on-demand file pull state.
type FileProgress struct {
	Token    string `json:"token,omitempty"`
	FileName string `json:"fileName,omitempty"`
	Received int64  `json:"received"`
	Total    int64  `json:"total"`
	Active   bool   `json:"active"`
	Done     bool   `json:"done"`
	Error    string `json:"error,omitempty"`
}

// Transport abstracts the built-in mesh userspace clipboard channel.
type Transport interface {
	SetClipboardCallbacks(onConn func(peer mesh.Device, conn net.Conn), onRevoke func(deviceID string))
	SetClipboardAccess(ctx context.Context, allow bool) error
	DialClipboard(ctx context.Context, deviceID string) (net.Conn, mesh.Device, error)
	ClipboardPeers() (self mesh.Device, peers []mesh.Device, running bool, blocked []string)
}

// SystemClipboard adapts OS clipboard monitoring, sensitive-content checks,
// reading, and writing.
type SystemClipboard interface {
	SupportsAutoWatch() bool
	Watch(ctx context.Context, onChange func())
	Read() (Payload, error)
	Write(Payload) error
}

// DeferredFileClipboard is optionally implemented by desktop SystemClipboard
// providers to publish a file promise immediately. Fulfillment must never do
// network I/O: paste targets resolve it synchronously on their UI thread.
type DeferredFileClipboard interface {
	WriteDeferredFile(meta PendingIncoming, fetch func(context.Context) (string, error)) error
	ClearDeferredFile()
}
