package main

import (
	"log"
	"net/netip"
	"sync"
)

// Input is one mouse or keyboard event. X and Y run 0..1 across the screen.
type Input struct {
	K    string  `json:"k"` // move, down, up, wheel, key
	X    float64 `json:"x,omitempty"`
	Y    float64 `json:"y,omitempty"`
	B    int     `json:"b,omitempty"`  // 0 left, 1 middle, 2 right
	DX   float64 `json:"dx,omitempty"` // wheel notches
	DY   float64 `json:"dy,omitempty"`
	Code string  `json:"code,omitempty"` // physical key, e.g. "KeyA"
	Down bool    `json:"down,omitempty"`
}

// Injector performs input on this PC.
type Injector interface {
	Move(x, y float64) error
	Button(b int, down bool) error
	Wheel(dx, dy float64) error
	Key(evdev uint16, down bool) error
	Close()
}

// newInjector is replaced in tests.
var newInjector = openInjector

// controlState covers both directions. Guarded by App.mu.
//
// Being controlled: nothing is injected unless granted is set, and only this
// PC's own window can set it.
type controlState struct {
	asking  netip.Addr // waiting for our answer
	opening netip.Addr // we said yes, the system is setting up
	granted netip.Addr
	held    *heldInput

	remote      netip.Addr // the PC we control, or asked to
	remoteState string     // "", asked, active
}

func (c *controlState) view() map[string]string {
	s := func(ip netip.Addr) string {
		if ip.IsValid() {
			return ip.String()
		}
		return ""
	}
	return map[string]string{"asking": s(c.asking), "opening": s(c.opening), "granted": s(c.granted),
		"remote": s(c.remote), "remoteState": c.remoteState}
}

// heldInput remembers what is pressed so it can all be released at the end.
type heldInput struct {
	mu      sync.Mutex
	inj     Injector
	keys    map[uint16]bool
	buttons map[int]bool
	closed  bool
}

func (h *heldInput) apply(in *Input) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	unit := func(v float64) float64 { return min(max(v, 0), 1) }
	switch in.K {
	case "move":
		return h.inj.Move(unit(in.X), unit(in.Y))
	case "down", "up":
		if in.B < 0 || in.B > 2 || (in.K == "up" && !h.buttons[in.B]) {
			return nil
		}
		if err := h.inj.Move(unit(in.X), unit(in.Y)); err != nil {
			return err
		}
		h.buttons[in.B] = in.K == "down"
		return h.inj.Button(in.B, in.K == "down")
	case "wheel":
		lim := func(v float64) float64 { return min(max(v, -10), 10) }
		return h.inj.Wheel(lim(in.DX), lim(in.DY))
	case "key":
		code, ok := keyCodes[in.Code]
		if !ok || (!in.Down && !h.keys[code]) {
			return nil
		}
		h.keys[code] = in.Down
		return h.inj.Key(code, in.Down)
	}
	return nil
}

func (h *heldInput) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for k, down := range h.keys {
		if down {
			_ = h.inj.Key(k, false)
		}
	}
	for b, down := range h.buttons {
		if down {
			_ = h.inj.Button(b, false)
		}
	}
	h.inj.Close()
}

// ---------- our PC being controlled ----------

// endControl stops any grant, pending or active.
func (a *App) endControl(why string) {
	a.mu.Lock()
	c := &a.control
	h := c.held
	var tell []*Peer
	for _, ip := range []netip.Addr{c.asking, c.opening, c.granted} {
		if p := a.peers[ip]; p != nil {
			tell = append(tell, p)
		}
	}
	c.asking, c.opening, c.granted, c.held = netip.Addr{}, netip.Addr{}, netip.Addr{}, nil
	a.mu.Unlock()
	if h != nil {
		h.close()
	}
	for _, p := range tell {
		p.send(Wire{T: "ctl", Ctl: "ended", Why: why})
	}
	a.pushState()
}

// controlPeerGone: they disconnected or stopped watching.
func (a *App) controlPeerGone(ip netip.Addr) {
	a.mu.Lock()
	c := &a.control
	mine := c.asking == ip || c.opening == ip || c.granted == ip
	a.mu.Unlock()
	if mine {
		a.endControl("You stopped watching")
	}
	if a.peer(ip) == nil {
		a.viewerControlEnded(ip, "They went offline")
	}
}

func (a *App) allow(ip netip.Addr) {
	a.mu.Lock()
	c := &a.control
	if !ip.IsValid() || c.asking != ip || !a.me.Share.On || !a.me.Share.Monitor {
		a.mu.Unlock()
		return
	}
	c.asking, c.opening = netip.Addr{}, ip
	share := a.me.Share
	a.mu.Unlock()
	a.pushState()

	inj, err := newInjector(share.W, share.H) // may wait for a system prompt
	a.mu.Lock()
	still := c.opening == ip
	if still && err == nil {
		c.opening, c.granted = netip.Addr{}, ip
		c.held = &heldInput{inj: inj, keys: map[uint16]bool{}, buttons: map[int]bool{}}
	}
	p := a.peers[ip]
	a.mu.Unlock()
	if err != nil {
		log.Print("control: ", err)
		a.toUI(map[string]any{"t": "error", "text": "Couldn't start remote control: " + err.Error()})
		if still {
			a.endControl("Their PC couldn't start remote control")
		}
		return
	}
	if !still {
		inj.Close()
		return
	}
	if p != nil {
		p.send(Wire{T: "ctl", Ctl: "granted"})
	}
	a.pushState()
}

func (a *App) onInput(from netip.Addr, in *Input) {
	a.mu.Lock()
	h := a.control.held
	ok := h != nil && from.IsValid() && a.control.granted == from
	a.mu.Unlock()
	if !ok {
		return
	}
	if err := h.apply(in); err != nil {
		log.Print("control: ", err)
		a.endControl("Their PC stopped remote control")
	}
}

// ---------- controlling someone else's PC ----------

func (a *App) viewerControlEnded(ip netip.Addr, why string) {
	a.mu.Lock()
	c := &a.control
	was := c.remote == ip && c.remoteState != ""
	if was {
		c.remote, c.remoteState = netip.Addr{}, ""
	}
	a.mu.Unlock()
	if was {
		a.toUI(map[string]any{"t": "notice", "text": why})
		a.pushState()
	}
}

// releaseRemote gives control back.
func (a *App) releaseRemote() {
	a.mu.Lock()
	c := &a.control
	p := a.peers[c.remote]
	c.remote, c.remoteState = netip.Addr{}, ""
	a.mu.Unlock()
	if p != nil {
		p.send(Wire{T: "ctl", Ctl: "release"})
		a.pushState()
	}
}

func (a *App) sendInput(in *Input) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.control.remoteState != "active" {
		return
	}
	if p := a.peers[a.control.remote]; p != nil {
		p.send(Wire{T: "input", Input: in})
	}
}

// onUIControl handles the buttons in our own window.
func (a *App) onUIControl(do string, ip netip.Addr) {
	switch do {
	case "request":
		a.mu.Lock()
		p, c := a.peers[ip], &a.control
		ok := p != nil && p.p.Share.On && p.p.Share.Monitor && c.remoteState == ""
		if ok {
			c.remote, c.remoteState = ip, "asked"
		}
		a.mu.Unlock()
		if ok {
			p.send(Wire{T: "ctl", Ctl: "request"})
			a.pushState()
		}
	case "release":
		a.releaseRemote()
	case "allow":
		go a.allow(ip)
	case "deny":
		a.endControl("They said no")
	case "stop":
		a.endControl("They took control back")
	}
}

// onControl handles what a peer sends.
func (a *App) onControl(p *Peer, what, why string) {
	a.mu.Lock()
	c := &a.control
	switch what {
	case "request":
		busy := c.asking.IsValid() || c.opening.IsValid() || c.granted.IsValid()
		ok := injectorSupported && a.ui != nil && a.me.Share.On && a.me.Share.Monitor && a.media.isViewer(p.ip)
		if ok && !busy {
			c.asking = p.ip
			a.mu.Unlock()
			a.pushState()
			return
		}
		a.mu.Unlock()
		if busy && ok {
			why = "Someone else is already controlling or asking"
		} else {
			why = "That screen can't be controlled"
		}
		p.send(Wire{T: "ctl", Ctl: "ended", Why: why})
	case "release":
		mine := c.asking == p.ip || c.opening == p.ip || c.granted == p.ip
		a.mu.Unlock()
		if mine {
			a.endControl("Released")
		}
	case "granted":
		if c.remote == p.ip && c.remoteState == "asked" {
			c.remoteState = "active"
		}
		a.mu.Unlock()
		a.pushState()
	case "ended":
		a.mu.Unlock()
		a.viewerControlEnded(p.ip, why)
	default:
		a.mu.Unlock()
	}
}
