package main

import (
	"errors"
	"fmt"
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

const injectorSupported = true

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	sendInputProc   = user32.NewProc("SendInput")
	systemMetrics   = user32.NewProc("GetSystemMetrics")
	enumMonitors    = user32.NewProc("EnumDisplayMonitors")
	setDPIAwareness = user32.NewProc("SetProcessDpiAwarenessContext")
)

type rect struct{ L, T, R, B int32 }

// winInjector uses SendInput. Windows blocks it for programs running as
// administrator and for UAC prompts, which is what we want.
type winInjector struct {
	mon, desk rect
}

// The INPUT structure, laid out for its mouse and keyboard forms.
type mouseInput struct {
	kind  uint32
	_     uint32
	dx    int32
	dy    int32
	data  uint32
	flags uint32
	time  uint32
	_     uint32
	extra uintptr
}

type keyInput struct {
	kind  uint32
	_     uint32
	vk    uint16
	scan  uint16
	flags uint32
	time  uint32
	_     uint32
	extra uintptr
	_     [8]byte
}

var monitors []rect

var monitorCallback = windows.NewCallback(func(_, _ uintptr, r *rect, _ uintptr) uintptr {
	monitors = append(monitors, *r)
	return 1
})

func openInjector(w, h int) (Injector, error) {
	if unsafe.Sizeof(mouseInput{}) != 40 || unsafe.Sizeof(keyInput{}) != 40 {
		return nil, errors.New("only 64-bit Windows is supported")
	}
	if setDPIAwareness.Find() == nil {
		setDPIAwareness.Call(^uintptr(3)) // per-monitor v2: real pixels
	}
	monitors = nil
	enumMonitors.Call(0, 0, monitorCallback, 0)
	var match []rect
	for _, m := range monitors {
		if int(m.R-m.L) == w && int(m.B-m.T) == h {
			match = append(match, m)
		}
	}
	if len(monitors) == 1 {
		match = monitors
	}
	// The browser doesn't say which monitor is shared, only its size. Guessing
	// would put clicks on the wrong screen, so refuse when it's ambiguous.
	if len(match) != 1 {
		return nil, fmt.Errorf("can't tell which of your %d monitors is shared (%dx%d)", len(monitors), w, h)
	}
	metric := func(i uintptr) int32 { r, _, _ := systemMetrics.Call(i); return int32(r) }
	x, y := metric(76), metric(77)
	return &winInjector{mon: match[0], desk: rect{x, y, x + metric(78), y + metric(79)}}, nil
}

func send(p unsafe.Pointer) error {
	if n, _, err := sendInputProc.Call(1, uintptr(p), 40); n != 1 {
		return fmt.Errorf("SendInput: %w", err)
	}
	return nil
}

func mouse(dx, dy int32, data, flags uint32) error {
	in := mouseInput{dx: dx, dy: dy, data: data, flags: flags}
	return send(unsafe.Pointer(&in))
}

func (i *winInjector) Move(x, y float64) error {
	scale := func(v float64, from, to, d0, d1 int32) int32 {
		px := float64(from-d0) + v*float64(to-from-1)
		return int32(math.Round(px * 65535 / float64(max(d1-d0-1, 1))))
	}
	// MOVE | VIRTUALDESK | ABSOLUTE
	return mouse(scale(x, i.mon.L, i.mon.R, i.desk.L, i.desk.R), scale(y, i.mon.T, i.mon.B, i.desk.T, i.desk.B), 0, 0x1|0x4000|0x8000)
}

func (i *winInjector) Button(b int, down bool) error {
	f := [...]uint32{0x2, 0x20, 0x8}[b]
	if !down {
		f <<= 1
	}
	return mouse(0, 0, 0, f)
}

func (i *winInjector) Wheel(dx, dy float64) error {
	if v := int32(math.Round(-dy * 120)); v != 0 {
		if err := mouse(0, 0, uint32(v), 0x800); err != nil {
			return err
		}
	}
	if v := int32(math.Round(dx * 120)); v != 0 {
		return mouse(0, 0, uint32(v), 0x1000)
	}
	return nil
}

func (i *winInjector) Key(code uint16, down bool) error {
	in := keyInput{kind: 1, scan: code, flags: 0x8} // by scan code
	if s, ok := extendedScan[code]; ok {
		in.scan, in.flags = s, in.flags|0x1
	}
	if !down {
		in.flags |= 0x2
	}
	return send(unsafe.Pointer(&in))
}

func (i *winInjector) Close() {}
