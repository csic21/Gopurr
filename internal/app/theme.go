package app

// Both appearances share semantic tokens consumed by NSH via
// native/ui/sync-assets.py -> theme.json and src/theme.ts.
type palette struct {
	Bg, Side, Surface, Hover, Border               string
	Selected, SelectedBorder                       string
	Text, Muted, Faint                             string
	Accent, AccentText, AccentHover, AccentPressed string
	Up, Down, Danger, Warn, Success                string
	Grid                                           string
	// CardBorder is one step stronger than Border so clipped cards stay
	// separable on small screens; InputBg is the recessed field fill.
	CardBorder string
	InputBg    string
	// PrimaryDark* is the saturated cobalt fill used for primary actions in
	// the dark appearance (the light appearance uses Accent* instead).
	PrimaryDark, PrimaryDarkHover, PrimaryDarkPressed, PrimaryDarkForeground string
	// Shared chrome roles consumed by NSH via sync-assets.py -> theme.json.
	LiftedSurface, LiftedSurfaceHover, LiftedBorder                              string
	SwitchOff, SwitchOffBorder, SwitchThumb                                      string
	SegmentedTrack, SegmentedTrackBorder, SegmentedIndicator, SegmentedIndBorder string
	Scrim, ToastBg, ToastBorder, ToastFg, ProgressTrack                          string
	Shadow, ShadowElevated, ShadowHighlight, ShadowSwitchThumb, PrimaryShadow    string
}

var darkPalette = palette{
	Bg:                    "#0c0e13",
	Side:                  "#101218",
	Surface:               "#151821",
	Hover:                 "#1e222e",
	Border:                "#242936",
	Selected:              "#1a2233",
	SelectedBorder:        "#395282",
	Text:                  "#eef1f6",
	Muted:                 "#9da6b8",
	Faint:                 "#8892a4",
	Accent:                "#6b9bff",
	AccentText:            "#0a101d",
	AccentHover:           "#80abff",
	AccentPressed:         "#5887ee",
	Up:                    "#78a5ff",
	Down:                  "#46cfa0",
	Danger:                "#f0808c",
	Warn:                  "#e2b86e",
	Success:               "#46cfa0",
	Grid:                  "#1d212c",
	CardBorder:            "#303747",
	InputBg:               "#11141c",
	PrimaryDark:           "#2e62e6",
	PrimaryDarkHover:      "#386bf0",
	PrimaryDarkPressed:    "#2452cc",
	PrimaryDarkForeground: "#ffffff",
	LiftedSurface:         "#1b1f2a",
	LiftedSurfaceHover:    "#232836",
	LiftedBorder:          "#2a3040",
	SwitchOff:             "#252b38",
	SwitchOffBorder:       "#333b4d",
	SwitchThumb:           "#ffffff",
	SegmentedTrack:        "#0b0d12",
	SegmentedTrackBorder:  "#222733",
	SegmentedIndicator:    "#202532",
	SegmentedIndBorder:    "#2e3546",
	Scrim:                 "#05070c",
	ToastBg:               "#222736",
	ToastBorder:           "#343b4f",
	ToastFg:               "#ffffff",
	ProgressTrack:         "#262c3d",
	Shadow:                "#000000",
	ShadowElevated:        "#000000",
	ShadowHighlight:       "#ffffff",
	ShadowSwitchThumb:     "#101828",
	PrimaryShadow:         "#0b1a4a",
}

var lightPalette = palette{
	Bg:                    "#f3f5f8",
	Side:                  "#eceff4",
	Surface:               "#ffffff",
	Hover:                 "#e6eaf1",
	Border:                "#dde2eb",
	Selected:              "#e9f0fd",
	SelectedBorder:        "#7e9ede",
	Text:                  "#111622",
	Muted:                 "#4b5568",
	Faint:                 "#5c6678",
	Accent:                "#2457d6",
	AccentText:            "#ffffff",
	AccentHover:           "#1d4bc0",
	AccentPressed:         "#173ea3",
	Up:                    "#2457d6",
	Down:                  "#0b7259",
	Danger:                "#c42b45",
	Warn:                  "#8c580e",
	Success:               "#0b7259",
	Grid:                  "#e5e9f0",
	CardBorder:            "#d5dbe7",
	InputBg:               "#ffffff",
	PrimaryDark:           "#2e62e6",
	PrimaryDarkHover:      "#386bf0",
	PrimaryDarkPressed:    "#2452cc",
	PrimaryDarkForeground: "#ffffff",
	LiftedSurface:         "#ffffff",
	LiftedSurfaceHover:    "#e6eaf1",
	LiftedBorder:          "#dde2eb",
	SwitchOff:             "#d4dbe6",
	SwitchOffBorder:       "#c5cedc",
	SwitchThumb:           "#ffffff",
	SegmentedTrack:        "#e6eaf2",
	SegmentedTrackBorder:  "#d6dce8",
	SegmentedIndicator:    "#ffffff",
	SegmentedIndBorder:    "#d8dfe9",
	Scrim:                 "#0b1224",
	ToastBg:               "#111622",
	ToastBorder:           "#262e40",
	ToastFg:               "#ffffff",
	ProgressTrack:         "#e2e7f0",
	Shadow:                "#0f172a",
	ShadowElevated:        "#131c30",
	ShadowHighlight:       "#ffffff",
	ShadowSwitchThumb:     "#101828",
	PrimaryShadow:         "#2457d6",
}
