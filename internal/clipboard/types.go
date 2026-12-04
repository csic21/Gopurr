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

	MIMEText  = "text/plain; charset=utf-8"
	MIMEImage = "image/png"

	MaxTextBytes   = 1 << 20  // 1 MiB
	MaxImageBytes  = 10 << 20 // 10 MiB
	MaxImageDim    = 8192
	MaxImagePixels = 33_554_432 // 32M pixels (~128 MiB RGBA cap)

	PairingCodeTTL     = 5 * time.Minute
	PairingMaxFailures = 3
	PairingLockout     = 60 * time.Second
	PendingTTL         = 60 * time.Second
	AntiEchoWindow     = 3 * time.Second
)

var (
	ErrSensitive   = errors.New("sensitive clipboard content skipped")
	ErrUnsupported = errors.New("clipboard format is not supported")
	ErrEmpty       = errors.New("clipboard is empty")
)

// Payload represents an in-memory clipboard item. Callers must call Zero()
// promptly after encryption or OS writeback so plaintext never lingers in RAM.
type Payload struct {
	Kind   string
	MIME   string
	Data   []byte
	SHA256 [32]byte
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
	PublicKey    []byte    `json:"publicKey"`
	AllowSend    bool      `json:"allowSend"`
	AllowReceive bool      `json:"allowReceive"`
	PairedAt     time.Time `json:"pairedAt"`
}

type PeerView struct {
	DeviceID     string    `json:"deviceId"`
	Name         string    `json:"name"`
	Fingerprint  string    `json:"fingerprint"`
	Online       bool      `json:"online"`
	Blocked      bool      `json:"blocked"`
	AllowSend    bool      `json:"allowSend"`
	AllowReceive bool      `json:"allowReceive"`
	PairedAt     time.Time `json:"pairedAt"`
}

type PairingView struct {
	Role       string    `json:"role"`  // "host" | "joiner"
	State      string    `json:"state"` // "waiting" | "confirming"
	Code       string    `json:"code,omitempty"`
	SAS        string    `json:"sas,omitempty"`
	PeerID     string    `json:"peerId,omitempty"`
	PeerName   string    `json:"peerName,omitempty"`
	ExpiresAt  time.Time `json:"expiresAt"`
	LockedTill time.Time `json:"lockedTill,omitempty"`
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
	MeshPeers       []MeshPeerOption `json:"meshPeers"`
	Pairing         *PairingView     `json:"pairing,omitempty"`
	LastActivity    string           `json:"lastActivity,omitempty"`
	Error           string           `json:"error,omitempty"`
}

type MeshPeerOption struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
	Online   bool   `json:"online"`
	Paired   bool   `json:"paired"`
	Blocked  bool   `json:"blocked"`
}

// PendingIncoming holds metadata (never content) for a single incoming item
// awaiting explicit user confirmation on platforms like Android.
type PendingIncoming struct {
	Token        string    `json:"token"`
	FromDeviceID string    `json:"fromDeviceId"`
	FromDevice   string    `json:"fromDevice"`
	Kind         string    `json:"kind"`
	Size         int       `json:"size"`
	ExpiresAt    time.Time `json:"expiresAt"`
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
