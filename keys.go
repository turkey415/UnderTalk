package main

// keyCodes maps the browser's physical key names to Linux evdev codes.
var keyCodes = map[string]uint16{
	"Escape":         1,
	"Digit1":         2,
	"Digit2":         3,
	"Digit3":         4,
	"Digit4":         5,
	"Digit5":         6,
	"Digit6":         7,
	"Digit7":         8,
	"Digit8":         9,
	"Digit9":         10,
	"Digit0":         11,
	"Minus":          12,
	"Equal":          13,
	"Backspace":      14,
	"Tab":            15,
	"KeyQ":           16,
	"KeyW":           17,
	"KeyE":           18,
	"KeyR":           19,
	"KeyT":           20,
	"KeyY":           21,
	"KeyU":           22,
	"KeyI":           23,
	"KeyO":           24,
	"KeyP":           25,
	"BracketLeft":    26,
	"BracketRight":   27,
	"Enter":          28,
	"ControlLeft":    29,
	"KeyA":           30,
	"KeyS":           31,
	"KeyD":           32,
	"KeyF":           33,
	"KeyG":           34,
	"KeyH":           35,
	"KeyJ":           36,
	"KeyK":           37,
	"KeyL":           38,
	"Semicolon":      39,
	"Quote":          40,
	"Backquote":      41,
	"ShiftLeft":      42,
	"Backslash":      43,
	"KeyZ":           44,
	"KeyX":           45,
	"KeyC":           46,
	"KeyV":           47,
	"KeyB":           48,
	"KeyN":           49,
	"KeyM":           50,
	"Comma":          51,
	"Period":         52,
	"Slash":          53,
	"ShiftRight":     54,
	"NumpadMultiply": 55,
	"AltLeft":        56,
	"Space":          57,
	"CapsLock":       58,
	"F1":             59,
	"F2":             60,
	"F3":             61,
	"F4":             62,
	"F5":             63,
	"F6":             64,
	"F7":             65,
	"F8":             66,
	"F9":             67,
	"F10":            68,
	"NumLock":        69,
	"ScrollLock":     70,
	"Numpad7":        71,
	"Numpad8":        72,
	"Numpad9":        73,
	"NumpadSubtract": 74,
	"Numpad4":        75,
	"Numpad5":        76,
	"Numpad6":        77,
	"NumpadAdd":      78,
	"Numpad1":        79,
	"Numpad2":        80,
	"Numpad3":        81,
	"Numpad0":        82,
	"NumpadDecimal":  83,
	"IntlBackslash":  86,
	"F11":            87,
	"F12":            88,
	"NumpadEnter":    96,
	"ControlRight":   97,
	"NumpadDivide":   98,
	"PrintScreen":    99,
	"AltRight":       100,
	"Home":           102,
	"ArrowUp":        103,
	"PageUp":         104,
	"ArrowLeft":      105,
	"ArrowRight":     106,
	"End":            107,
	"ArrowDown":      108,
	"PageDown":       109,
	"Insert":         110,
	"Delete":         111,
	"MetaLeft":       125,
	"MetaRight":      126,
	"ContextMenu":    127,
}

// extendedScan gives the Windows scan code (sent with the E0 flag) for keys
// whose evdev code differs. All other evdev codes here equal the scan code.
var extendedScan = map[uint16]uint16{
	96:  0x1c, // NumpadEnter
	97:  0x1d, // ControlRight
	98:  0x35, // NumpadDivide
	99:  0x37, // PrintScreen
	100: 0x38, // AltRight
	102: 0x47, // Home
	103: 0x48, // ArrowUp
	104: 0x49, // PageUp
	105: 0x4b, // ArrowLeft
	106: 0x4d, // ArrowRight
	107: 0x4f, // End
	108: 0x50, // ArrowDown
	109: 0x51, // PageDown
	110: 0x52, // Insert
	111: 0x53, // Delete
	125: 0x5b, // MetaLeft
	126: 0x5c, // MetaRight
	127: 0x5d, // ContextMenu
}
