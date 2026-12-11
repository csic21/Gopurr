// Package engine is Gopurr's host-independent application boundary. It contains
// no UI framework, OS proxy mutation, privileged service, or mobile VPN host.
// Each process owns at most one engine because mihomo itself uses singletons.
package engine

import (
	"encoding/json"
	"time"

	"gopurr/internal/patch"
	"gopurr/internal/profile"
)

const APIVersion = 1
const MaxDocumentBytes = 16 << 20

type Options struct {
	// Home is required and absolute. Hosts must provide their own application
	// sandbox, separate from the existing desktop application's data directory.
	Home string `json:"home"`
	// MixedPort is a loopback-only HTTP/SOCKS port. Zero picks an available port.
	MixedPort int `json:"mixedPort,omitempty"`
}

type Request struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error codes are stable protocol tokens; messages may be displayed to users.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

type Capabilities struct {
	SystemProxy bool `json:"systemProxy"`
	Tun         bool `json:"tun"`
}

type Traffic struct {
	Up          int64  `json:"up"`
	Down        int64  `json:"down"`
	UpTotal     int64  `json:"upTotal"`
	DownTotal   int64  `json:"downTotal"`
	Connections int    `json:"connections"`
	Memory      uint64 `json:"memory"`
	At          int64  `json:"at"`
}

// TrafficRates is the lightweight notification sample, without slow statistics.
type TrafficRates struct {
	Up        int64 `json:"up"`
	Down      int64 `json:"down"`
	UpTotal   int64 `json:"upTotal"`
	DownTotal int64 `json:"downTotal"`
	At        int64 `json:"at"`
}

type MeshSummary struct {
	Managed     bool   `json:"managed"`
	Running     bool   `json:"running"`
	State       string `json:"state"`
	SelfName    string `json:"selfName,omitempty"`
	SelfIP      string `json:"selfIP,omitempty"`
	Tailnet     string `json:"tailnet,omitempty"`
	PeerCount   int    `json:"peerCount"`
	ShieldsUp   bool   `json:"shieldsUp"`
	AuthURL     string `json:"authURL,omitempty"`
	AccessReady bool   `json:"accessReady"`
	Error       string `json:"error,omitempty"`
}

type Status struct {
	APIVersion        int          `json:"apiVersion"`
	Running           bool         `json:"running"`
	ActiveProfile     string       `json:"activeProfile"`
	MixedPort         int          `json:"mixedPort"`
	Mode              string       `json:"mode"`
	SystemProxy       bool         `json:"systemProxy"`
	Tun               bool         `json:"tun"`
	VPNSupported      bool         `json:"vpnSupported"`
	Capabilities      Capabilities `json:"capabilities"`
	Traffic           Traffic      `json:"traffic"`
	Error             string       `json:"error,omitempty"`
	Busy              bool         `json:"busy"`
	Operation         *Operation   `json:"operation,omitempty"`
	ReconnectRequired bool         `json:"reconnectRequired"`
	TunnelPlanVersion int          `json:"tunnelPlanVersion"`
	AppScope          AppScope     `json:"appScope"`
	Mesh              *MeshSummary `json:"mesh,omitempty"`
}

type Operation struct {
	Method    string `json:"method"`
	ProfileID string `json:"profileId,omitempty"`
	Phase     string `json:"phase"`
}

type Profile struct {
	ID                  string                    `json:"id"`
	Name                string                    `json:"name"`
	Kind                string                    `json:"kind"`
	Source              string                    `json:"source"`
	Updated             time.Time                 `json:"updated"`
	Active              bool                      `json:"active"`
	ReconnectRequired   bool                      `json:"reconnectRequired"`
	Info                profile.Info              `json:"info"`
	UserAgent           string                    `json:"userAgent,omitempty"`
	UpdateHours         *int                      `json:"updateHours,omitempty"`
	UseProxy            bool                      `json:"useProxy,omitempty"`
	IsAggregate         bool                      `json:"isAggregate"`
	HasPath             bool                      `json:"hasPath"`
	IsPureLocal         bool                      `json:"isPureLocal"`
	NodeCount           int                       `json:"nodeCount"`
	LocalNodeCount      int                       `json:"localNodeCount"`
	EditedNodeCount     int                       `json:"editedNodeCount"`
	EditedGroupCount    int                       `json:"editedGroupCount"`
	ExtraRuleCount      int                       `json:"extraRuleCount"`
	TemplateCount       int                       `json:"templateCount"`
	LastError           string                    `json:"lastError,omitempty"`
	DependentAggregates []profile.AggregateRef    `json:"dependentAggregates"`
	Aggregate           *profile.AggregateSummary `json:"aggregate,omitempty"`
}

type ProfileMutation struct {
	Profile           *Profile `json:"profile,omitempty"`
	Saved             bool     `json:"saved"`
	Applied           bool     `json:"applied"`
	ReconnectRequired bool     `json:"reconnectRequired"`
	Status            Status   `json:"status"`
}

// ProfileExport is a standalone subscription file: the cached YAML with this
// profile's own templates, merge YAML, DNS settings, proxy edits, and extra
// rules applied. Global additions and app-managed network settings are not
// included, so the file imports cleanly into other Mihomo clients.
type ProfileExport struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	FileName string `json:"fileName"`
	Content  string `json:"content"`
}

type ProfileEditor struct {
	ID                  string                    `json:"id"`
	Name                string                    `json:"name"`
	URL                 string                    `json:"url"`
	Kind                string                    `json:"kind"`
	Info                profile.Info              `json:"info"`
	UserAgent           string                    `json:"userAgent,omitempty"`
	UpdateHours         *int                      `json:"updateHours,omitempty"`
	UseProxy            bool                      `json:"useProxy"`
	IsAggregate         bool                      `json:"isAggregate"`
	HasPath             bool                      `json:"hasPath"`
	IsPureLocal         bool                      `json:"isPureLocal"`
	NodeCount           int                       `json:"nodeCount"`
	LocalNodeCount      int                       `json:"localNodeCount"`
	EditedNodeCount     int                       `json:"editedNodeCount"`
	EditedGroupCount    int                       `json:"editedGroupCount"`
	ExtraRuleCount      int                       `json:"extraRuleCount"`
	TemplateCount       int                       `json:"templateCount"`
	LastError           string                    `json:"lastError,omitempty"`
	DependentAggregates []profile.AggregateRef    `json:"dependentAggregates"`
	Aggregate           *profile.AggregateSummary `json:"aggregate,omitempty"`
}

type ProviderNodeInfo struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Type     string `json:"type"`
}

type ProxyEditorNode struct {
	Source  string           `json:"source"`
	LocalID string           `json:"localId,omitempty"`
	Name    string           `json:"name"`
	Type    string           `json:"type"`
	Server  string           `json:"server"`
	Port    int              `json:"port"`
	Options map[string]any   `json:"options"`
	Edited  bool             `json:"edited"`
	Missing bool             `json:"missing"`
	Base    *patch.ProxyNode `json:"base,omitempty"`
}

type ProxyEditorGroup struct {
	Source           string            `json:"source"`
	Name             string            `json:"name"`
	Type             string            `json:"type"`
	Members          []string          `json:"members"`
	InheritedMembers []string          `json:"inheritedMembers"`
	AppendMembers    []string          `json:"appendMembers"`
	Explicit         bool              `json:"explicit"`
	ExplicitMembers  bool              `json:"explicitMembers"`
	Edited           bool              `json:"edited"`
	Missing          bool              `json:"missing"`
	Deleted          bool              `json:"deleted"`
	Use              []string          `json:"use"`
	IncludeAll       bool              `json:"includeAll"`
	Base             *patch.ProxyGroup `json:"base,omitempty"`
}

type ProxyEditorPayload struct {
	ID             string             `json:"id"`
	ProfileID      string             `json:"profileId"`
	ProfileName    string             `json:"profileName"`
	ProfileKind    string             `json:"profileKind"`
	IsPureLocal    bool               `json:"isPureLocal"`
	Nodes          []ProxyEditorNode  `json:"nodes"`
	Groups         []ProxyEditorGroup `json:"groups"`
	Edits          *patch.ProxyEdits  `json:"edits"`
	Options        []string           `json:"options"`
	AvailableNames []string           `json:"availableNames"`
	ProviderNodes  []ProviderNodeInfo `json:"providerNodes"`
}

type ProfileList struct {
	Active   string    `json:"active"`
	Profiles []Profile `json:"profiles"`
}

type Member struct {
	Name  string  `json:"name"`
	Type  string  `json:"type"`
	Delay *uint16 `json:"delay,omitempty"`
}

type Group struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Now     string   `json:"now"`
	Hidden  bool     `json:"hidden"`
	Members []Member `json:"members"`
}

type GroupList struct {
	Groups     []Group `json:"groups"`
	Preview    bool    `json:"preview,omitempty"`
	Incomplete bool    `json:"incomplete,omitempty"`
}

type Log struct {
	At    time.Time `json:"at"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
}
