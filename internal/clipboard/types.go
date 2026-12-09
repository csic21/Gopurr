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
	MIMEJPEG  = "image/jpeg"
	MIMEWebP  = "image/webp"
	MIMEGIF   = "image/gif"
	MIMEFile  = "application/octet-stream"

	MaxTextBytes              = 1 << 20   // 1 MiB plain text
	MaxHTMLBytes              = 4 << 20   // 4 MiB optional HTML flavor accompanying text
	MaxImageBytes             = 25 << 20  // 25 MiB wire image cap for desktop (original encoding or PNG)
	MaxMobileImageBytes       = 10 << 20  // 10 MiB cap for mobile (!SupportsAutoWatch)
	MaxRawImageBytes          = 128 << 20 // 128 MiB raw TIFF/DIB read cap before NormalizeImage
	MaxInlineFileBytes  int64 = 25 << 20  // 25 MiB total for Tier-1 single-stream eager push
	MaxAutoPullBytes    int64 = 100 << 20 // 100 MiB total for Tier-2 automatic desktop background pull
	MaxFileBytes        int64 = 500 << 20 // 500 MiB max total per clipboard file item
	MaxFileCount              = 256       // max total entries across multi-file / directory copy
	MaxImageDim               = 8192
	MaxImagePixels            = 33_554_432 // 32M pixels (~128 MiB RGBA cap)

	PendingTTL           = 60 * time.Second
	FileOfferTTL         = 10 * time.Minute
	CacheTTL             = 30 * time.Minute
	CacheMaxItems        = 16
	CacheMaxBytes  int64 = 512 << 20
	AntiEchoWindow       = 10 * time.Second
)

var (
	ErrSensitive   = errors.New("sensitive clipboard content skipped")
	ErrUnsupported = errors.New("clipboard format is not supported")
	ErrEmpty       = errors.New("clipboard is empty")
)

// Payload represents an in-memory clipboard item or one or more local file/dir references.
// Callers must call Zero() promptly after encryption or OS writeback.
type Payload struct {
	Kind string
	MIME string
	Data []byte
	// HTML is an optional rich-text flavor accompanying a KindText payload.
	// It is only sent to peers that negotiated SupportsHTML; the plain text
	// in Data always remains the fallback.
	HTML      []byte
	SHA256    [32]byte
	FilePath  string
	FilePaths []string
	FileName  string
	FileSize  int64
}

// Paths returns all local file/directory paths carried by this payload.
func (p Payload) Paths() []string {
	if len(p.FilePaths) > 0 {
		return p.FilePaths
	}
	if p.FilePath != "" {
		return []string{p.FilePath}
	}
	return nil
}

func (p *Payload) Zero() {
	if p == nil {
		return
	}
	clear(p.Data)
	p.Data = nil
	clear(p.HTML)
	p.HTML = nil
	clear(p.SHA256[:])
}

// FileEntry describes a single file or directory within a clipboard file manifest.
type FileEntry struct {
	RelPath string   `json:"relPath"`
	Size    int64    `json:"size"`
	IsDir   bool     `json:"isDir,omitempty"`
	SHA256  [32]byte `json:"sha256,omitempty"`
}

// FileManifest describes a validated local or remote set of 1..N files and/or directories.
type FileManifest struct {
	Roots       []string
	Entries     []FileEntry
	Sources     []string // parallel to Entries; local absolute path for regular files on sender
	TotalSize   int64
	FileCount   int
	DisplayName string
	MIME        string
	Fingerprint [32]byte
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
	// Fingerprint is the pinned Ed25519 identity fingerprint learned on the
	// first successful handshake (TOFU); empty until the peer is pinned.
	Fingerprint string `json:"fingerprint,omitempty"`
	// PinMismatch is true when the peer presented a different identity key
	// than the pinned one; sync to/from that peer is refused until the user
	// explicitly resets the pin from the peer row.
	PinMismatch bool `json:"pinMismatch,omitempty"`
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

// PendingIncoming holds metadata (never content) for an incoming item awaiting
// mobile confirmation, large-file download, or desktop Save to Downloads.
type PendingIncoming struct {
	Token        string    `json:"token"`
	FromDeviceID string    `json:"fromDeviceId"`
	FromDevice   string    `json:"fromDevice"`
	Kind         string    `json:"kind"`
	Size         int64     `json:"size"`
	FileName     string    `json:"fileName,omitempty"`
	FileCount    int       `json:"fileCount,omitempty"`
	MIME         string    `json:"mime,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt"`
	Ready        bool      `json:"ready,omitempty"`
}

// FileProgress reports active or recently completed file transfer state.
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
// reading, and eager materialized writing.
type SystemClipboard interface {
	SupportsAutoWatch() bool
	Watch(ctx context.Context, onChange func())
	Read() (Payload, error)
	Write(Payload) error
}
