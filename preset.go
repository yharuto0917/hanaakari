package hanaakari

// Preset selects a built-in toolset for a session.
type Preset string

// Supported toolset presets.
const (
	// PresetCoding enables the built-in coding tools (read, write, edit, bash) and requires a work directory.
	PresetCoding Preset = "coding"
	// PresetReadOnly enables only read-only workspace tools and requires a work directory.
	PresetReadOnly Preset = "read_only"
	// PresetEmpty enables no built-in tools.
	PresetEmpty Preset = "empty"
)

func isValidPreset(p Preset) bool {
	switch p {
	case PresetCoding, PresetReadOnly, PresetEmpty:
		return true
	default:
		return false
	}
}

func presetRequiresWorkDir(p Preset) bool {
	return p == PresetCoding || p == PresetReadOnly
}
