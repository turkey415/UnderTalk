package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type uiConn struct {
	c   *websocket.Conn
	out chan []byte
}

func (u *uiConn) send(v any) {
	b, _ := json.Marshal(v)
	select {
	case u.out <- b:
	default:
		go u.c.CloseNow()
	}
}

type uiMsg struct {
	T       string `json:"t"`
	Server  string `json:"server"`
	Key     string `json:"key"`
	Name    string `json:"name"`
	Channel string `json:"channel"`
	Text    string `json:"text"`
	Room    string `json:"room"`
	Muted   bool   `json:"muted"`
	SDP     string `json:"sdp"`
	Share   Share  `json:"share"`
	On      bool   `json:"on"`
	Kind    string `json:"kind"`
	CamMid  string `json:"camMid"`
	Peer    string `json:"peer"`
	Do      string `json:"do"`
	Input   *Input `json:"input"`
}

// serveUI talks to the one open window. Opening another replaces it.
func (a *App) serveUI(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	u := &uiConn{c: c, out: make(chan []byte, 512)}
	a.mu.Lock()
	old := a.ui
	a.ui = u
	a.mu.Unlock()
	if old != nil {
		old.c.Close(4000, "opened in another window")
		a.uiGone()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	go func() {
		defer c.CloseNow()
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-u.out:
				wctx, done := context.WithTimeout(ctx, 10*time.Second)
				err := c.Write(wctx, websocket.MessageText, b)
				done()
				if err != nil {
					return
				}
			}
		}
	}()
	a.pushState()
	u.send(map[string]any{"t": "msgs", "msgs": a.store.Missing(nil)})
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			break
		}
		var m uiMsg
		if json.Unmarshal(b, &m) == nil {
			a.onUI(u, &m)
		}
	}
	a.mu.Lock()
	mine := a.ui == u
	if mine {
		a.ui = nil
	}
	a.mu.Unlock()
	if mine {
		a.uiGone()
	}
}

// uiGone: with no window there is no mic, no share and nobody to stop a
// remote controller, so all of them end.
func (a *App) uiGone() {
	a.endControl("The window was closed")
	a.releaseRemote()
	a.setPresence(func(p *Presence) { p.Voice, p.Share, p.Cam = "", Share{}, false })
	a.media.UnwatchAll()
	a.media.CloseViewers("") // after the change above, or viewers would reconnect
	a.media.ClosePC()
}

func (a *App) onUI(u *uiConn, m *uiMsg) {
	fail := func(s string) { u.send(map[string]any{"t": "error", "text": s}) }
	switch m.T {
	case "join":
		name := strings.TrimSpace(clip(m.Name, 24))
		server := strings.TrimRight(strings.TrimSpace(m.Server), "/")
		if !strings.Contains(server, "://") {
			server = "https://" + server
		}
		x, err := url.Parse(server)
		if err != nil || x.Host == "" || (x.Scheme != "https" && x.Scheme != "http") {
			fail("That server address doesn't look right")
			return
		}
		if strings.Trim(notHost.ReplaceAllString(strings.ToLower(name), ""), " ") == "" {
			fail("Your name needs at least one letter or number")
			return
		}
		a.mu.Lock()
		if a.status != "setup" {
			a.mu.Unlock()
			return
		}
		ask := ""
		if a.cfg.Control == server {
			ask = a.cfg.Ask
		}
		a.cfg = Config{Control: server, Name: name, Ask: ask}
		a.me.Name = name
		err = a.saveConfig()
		a.mu.Unlock()
		if err != nil {
			fail(err.Error())
			return
		}
		go a.Join(strings.TrimSpace(m.Key))
	case "cancelJoin":
		a.mu.Lock()
		cancel := a.cancelJoin
		a.mu.Unlock()
		if cancel != nil {
			a.clearRequest()
			cancel()
		}
	case "say":
		text := strings.TrimSpace(m.Text)
		if text == "" || !slices.Contains(channels, m.Channel) {
			return
		}
		a.mu.Lock()
		name := a.me.Name
		a.mu.Unlock()
		msg, err := a.store.Say(m.Channel, name, text)
		if err != nil {
			fail(err.Error())
			return
		}
		a.broadcast(Wire{T: "msgs", Msgs: []*Message{msg}})
		u.send(map[string]any{"t": "msgs", "msgs": []*Message{msg}})
	case "voice":
		if m.Room == "" || slices.Contains(rooms, m.Room) {
			a.setPresence(func(p *Presence) { p.Voice = m.Room })
		}
	case "mute":
		a.setPresence(func(p *Presence) { p.Muted = m.Muted })
	case "offer":
		answer, err := a.media.Offer(m.SDP, m.CamMid)
		if err != nil {
			fail("Audio/video setup failed: " + err.Error())
			return
		}
		u.send(map[string]any{"t": "answer", "sdp": answer})
	case "share":
		if !m.Share.On {
			m.Share = Share{}
			a.endControl("The share ended")
		}
		a.setPresence(func(p *Presence) { p.Share = m.Share })
		if !m.Share.On {
			a.media.CloseViewers(kindScreen) // after the change above, or viewers would reconnect
		}
	case "cam":
		a.setPresence(func(p *Presence) { p.Cam = m.On })
		if !m.On {
			a.media.CloseViewers(kindCam)
		}
	case "watch":
		ip, _ := netip.ParseAddr(m.Peer)
		kind := kindOf(m.Kind)
		if m.On {
			a.media.Watch(ip, kind)
			a.pushState()
			return
		}
		a.mu.Lock()
		controlled := kind == kindScreen && a.control.remote == ip
		a.mu.Unlock()
		if controlled {
			a.releaseRemote()
		}
		a.media.Unwatch(ip, kind)
	case "ctl":
		ip, _ := netip.ParseAddr(m.Peer)
		a.onUIControl(m.Do, ip)
	case "input":
		if m.Input != nil {
			a.sendInput(m.Input)
		}
	}
}
