package main

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const injectorSupported = true

const (
	portalDest = "org.freedesktop.portal.Desktop"
	portalPath = "/org/freedesktop/portal/desktop"
	remoteIf   = "org.freedesktop.portal.RemoteDesktop."
)

// portalInjector uses the desktop's own remote-control portal, which shows
// its own prompt and works on Wayland without root.
type portalInjector struct {
	conn    *dbus.Conn
	obj     dbus.BusObject
	session dbus.ObjectPath
	stream  uint32
	w, h    float64
}

func openInjector(_, _ int) (Injector, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	p := &portalInjector{conn: conn, obj: conn.Object(portalDest, portalPath)}
	if err := p.open(); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *portalInjector) open() error {
	sigs := make(chan *dbus.Signal, 16)
	p.conn.Signal(sigs)
	defer p.conn.RemoveSignal(sigs)
	n := 0
	sender := strings.ReplaceAll(strings.TrimPrefix(p.conn.Names()[0], ":"), ".", "_")
	// request makes a portal call and waits for its answer.
	request := func(method string, opts map[string]dbus.Variant, args ...any) (map[string]dbus.Variant, error) {
		n++
		token := fmt.Sprintf("undertalk%d", n)
		path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)
		match := []dbus.MatchOption{dbus.WithMatchObjectPath(path), dbus.WithMatchInterface("org.freedesktop.portal.Request")}
		if err := p.conn.AddMatchSignal(match...); err != nil {
			return nil, err
		}
		defer p.conn.RemoveMatchSignal(match...)
		opts["handle_token"] = dbus.MakeVariant(token)
		if err := p.obj.Call(method, 0, append(args, opts)...).Err; err != nil {
			return nil, err
		}
		timeout := time.After(2 * time.Minute)
		for {
			select {
			case s := <-sigs:
				if s == nil {
					return nil, errors.New("lost the desktop portal")
				}
				if s.Path != path || len(s.Body) != 2 {
					continue
				}
				code, _ := s.Body[0].(uint32)
				res, _ := s.Body[1].(map[string]dbus.Variant)
				if code != 0 {
					return nil, errors.New("the system prompt was cancelled")
				}
				return res, nil
			case <-timeout:
				return nil, errors.New("the system prompt was not answered")
			}
		}
	}
	v := func(x any) dbus.Variant { return dbus.MakeVariant(x) }

	res, err := request(remoteIf+"CreateSession", map[string]dbus.Variant{"session_handle_token": v("undertalk")})
	if err != nil {
		return err
	}
	switch h := res["session_handle"].Value().(type) {
	case string:
		p.session = dbus.ObjectPath(h)
	case dbus.ObjectPath:
		p.session = h
	}
	if !p.session.IsValid() {
		return errors.New("the desktop portal gave no session")
	}
	if _, err = request(remoteIf+"SelectDevices", map[string]dbus.Variant{"types": v(uint32(3))}, p.session); err != nil {
		return err
	}
	// Absolute mouse positions need a screen in the same session.
	if _, err = request("org.freedesktop.portal.ScreenCast.SelectSources",
		map[string]dbus.Variant{"types": v(uint32(1)), "multiple": v(false)}, p.session); err != nil {
		return err
	}
	res, err = request(remoteIf+"Start", map[string]dbus.Variant{}, p.session, "")
	if err != nil {
		return err
	}
	if dev, _ := res["devices"].Value().(uint32); dev&3 != 3 {
		return errors.New("the system did not allow both mouse and keyboard")
	}
	var streams []struct {
		Node  uint32
		Props map[string]dbus.Variant
	}
	if err := res["streams"].Store(&streams); err != nil || len(streams) == 0 {
		return errors.New("no screen was chosen in the system prompt")
	}
	var size struct{ W, H int32 }
	if err := streams[0].Props["size"].Store(&size); err != nil || size.W <= 0 || size.H <= 0 {
		return errors.New("the system did not report the screen size")
	}
	p.stream, p.w, p.h = streams[0].Node, float64(size.W), float64(size.H)
	return nil
}

func (p *portalInjector) call(method string, args ...any) error {
	return p.obj.Call(remoteIf+method, 0, append([]any{p.session, map[string]dbus.Variant{}}, args...)...).Err
}

func (p *portalInjector) Move(x, y float64) error {
	return p.call("NotifyPointerMotionAbsolute", p.stream, x*(p.w-1), y*(p.h-1))
}

func state(down bool) uint32 {
	if down {
		return 1
	}
	return 0
}

func (p *portalInjector) Button(b int, down bool) error {
	return p.call("NotifyPointerButton", [...]int32{0x110, 0x112, 0x111}[b], state(down))
}

func (p *portalInjector) Wheel(dx, dy float64) error {
	for axis, v := range []float64{dy, dx} {
		if steps := int32(math.Round(v)); steps != 0 {
			if err := p.call("NotifyPointerAxisDiscrete", uint32(axis), steps); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *portalInjector) Key(code uint16, down bool) error {
	return p.call("NotifyKeyboardKeycode", int32(code), state(down))
}

func (p *portalInjector) Close() {
	if p.session != "" {
		p.conn.Object(portalDest, p.session).Call("org.freedesktop.portal.Session.Close", 0)
	}
	p.conn.Close()
}
