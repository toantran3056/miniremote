package input

// KeySpec maps a W3C KeyboardEvent.code to a Windows Set-1 scancode + extended flag,
// or a virtual key (VK) for media keys that Windows processes via VK rather than scancode.
type KeySpec struct {
	Scan     uint16
	Extended bool
	VK       uint16 // non-zero only for VK-based media keys
}

var codeMap = map[string]KeySpec{
	// Letters (US QWERTY physical positions — Set-1 scancodes)
	"KeyA": {Scan: 0x1E}, "KeyB": {Scan: 0x30}, "KeyC": {Scan: 0x2E}, "KeyD": {Scan: 0x20},
	"KeyE": {Scan: 0x12}, "KeyF": {Scan: 0x21}, "KeyG": {Scan: 0x22}, "KeyH": {Scan: 0x23},
	"KeyI": {Scan: 0x17}, "KeyJ": {Scan: 0x24}, "KeyK": {Scan: 0x25}, "KeyL": {Scan: 0x26},
	"KeyM": {Scan: 0x32}, "KeyN": {Scan: 0x31}, "KeyO": {Scan: 0x18}, "KeyP": {Scan: 0x19},
	"KeyQ": {Scan: 0x10}, "KeyR": {Scan: 0x13}, "KeyS": {Scan: 0x1F}, "KeyT": {Scan: 0x14},
	"KeyU": {Scan: 0x16}, "KeyV": {Scan: 0x2F}, "KeyW": {Scan: 0x11}, "KeyX": {Scan: 0x2D},
	"KeyY": {Scan: 0x15}, "KeyZ": {Scan: 0x2C},

	// Top row digits
	"Digit1": {Scan: 0x02}, "Digit2": {Scan: 0x03}, "Digit3": {Scan: 0x04}, "Digit4": {Scan: 0x05},
	"Digit5": {Scan: 0x06}, "Digit6": {Scan: 0x07}, "Digit7": {Scan: 0x08}, "Digit8": {Scan: 0x09},
	"Digit9": {Scan: 0x0A}, "Digit0": {Scan: 0x0B},

	// Punctuation & symbols
	"Minus": {Scan: 0x0C}, "Equal": {Scan: 0x0D}, "BracketLeft": {Scan: 0x1A}, "BracketRight": {Scan: 0x1B},
	"Backslash": {Scan: 0x2B}, "Semicolon": {Scan: 0x27}, "Quote": {Scan: 0x28}, "Backquote": {Scan: 0x29},
	"Comma": {Scan: 0x33}, "Period": {Scan: 0x34}, "Slash": {Scan: 0x35}, "IntlBackslash": {Scan: 0x56},

	// Core control keys
	"Escape": {Scan: 0x01}, "Backspace": {Scan: 0x0E}, "Tab": {Scan: 0x0F},
	"Enter": {Scan: 0x1C}, "Space": {Scan: 0x39}, "CapsLock": {Scan: 0x3A},

	// Modifiers
	"ShiftLeft":    {Scan: 0x2A},
	"ShiftRight":   {Scan: 0x36},
	"ControlLeft":  {Scan: 0x1D},
	"ControlRight": {Scan: 0x1D, Extended: true},
	"AltLeft":      {Scan: 0x38},
	"AltRight":     {Scan: 0x38, Extended: true},
	"MetaLeft":     {Scan: 0x5B, Extended: true},
	"MetaRight":    {Scan: 0x5C, Extended: true},
	"ContextMenu":  {Scan: 0x5D, Extended: true},

	// Function keys
	"F1": {Scan: 0x3B}, "F2": {Scan: 0x3C}, "F3": {Scan: 0x3D}, "F4": {Scan: 0x3E},
	"F5": {Scan: 0x3F}, "F6": {Scan: 0x40}, "F7": {Scan: 0x41}, "F8": {Scan: 0x42},
	"F9": {Scan: 0x43}, "F10": {Scan: 0x44}, "F11": {Scan: 0x57}, "F12": {Scan: 0x58},

	// Navigation & system (Extended!)
	"PrintScreen": {Scan: 0x37, Extended: true},
	"ScrollLock":  {Scan: 0x46},
	"Pause":       {Scan: 0x45},
	"Insert":      {Scan: 0x52, Extended: true},
	"Delete":      {Scan: 0x53, Extended: true},
	"Home":        {Scan: 0x47, Extended: true},
	"End":         {Scan: 0x4F, Extended: true},
	"PageUp":      {Scan: 0x49, Extended: true},
	"PageDown":    {Scan: 0x51, Extended: true},
	"ArrowUp":     {Scan: 0x48, Extended: true},
	"ArrowDown":   {Scan: 0x50, Extended: true},
	"ArrowLeft":   {Scan: 0x4B, Extended: true},
	"ArrowRight":  {Scan: 0x4D, Extended: true},

	// Numpad
	"NumLock":        {Scan: 0x45, Extended: true},
	"NumpadDivide":   {Scan: 0x35, Extended: true},
	"NumpadMultiply": {Scan: 0x37},
	"NumpadSubtract": {Scan: 0x4A},
	"NumpadAdd":      {Scan: 0x4E},
	"NumpadEnter":    {Scan: 0x1C, Extended: true},
	"NumpadDecimal":  {Scan: 0x53},
	"Numpad0": {Scan: 0x52}, "Numpad1": {Scan: 0x4F}, "Numpad2": {Scan: 0x50}, "Numpad3": {Scan: 0x51},
	"Numpad4": {Scan: 0x4B}, "Numpad5": {Scan: 0x4C}, "Numpad6": {Scan: 0x4D},
	"Numpad7": {Scan: 0x47}, "Numpad8": {Scan: 0x48}, "Numpad9": {Scan: 0x49},

	// Media keys (Windows VK codes)
	"AudioVolumeMute":    {VK: 0xAD},
	"AudioVolumeDown":    {VK: 0xAE},
	"AudioVolumeUp":      {VK: 0xAF},
	"MediaTrackNext":     {VK: 0xB0},
	"MediaTrackPrevious": {VK: 0xB1},
	"MediaStop":          {VK: 0xB2},
	"MediaPlayPause":     {VK: 0xB3},
}

// CodeToKeySpec looks up a W3C KeyboardEvent.code.
func CodeToKeySpec(code string) (KeySpec, bool) {
	spec, ok := codeMap[code]
	return spec, ok
}
