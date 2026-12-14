package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"tailscale.com/tsnet"
)

const (
	port       = "7447" // the only port used between peers (TCP and UDP)
	hostPrefix = "undertalk-"
	maxVoice   = 8
)

var (
	channels = []string{"general", "links", "gaming"}
	rooms    = []string{"Lobby", "Squad"}
)

type Share struct {
	On      bool `json:"on"`
	W       int  `json:"w"`
	H       int  `json:"h"`
	Monitor bool `json:"monitor"` // a whole screen, so control is possible
}

// Presence is what each peer tells the others about itself.
type Presence struct {
	Name  string `json:"name"`
	Pub   string `json:"pub"`
	Voice string `json:"voice"`
	Muted bool   `json:"muted"`
	Share Share  `json:"share"`
	Cam   bool   `json:"cam"`
}

// Wire is a message between two peers.
type Wire struct {
	T        string            `json:"t"` // presence, have, msgs, ctl, input
	Presence *Presence         `json:"presence,omitempty"`
	Have     map[string]uint64 `json:"have,omitempty"`
	Msgs     []*Message        `json:"msgs,omitempty"`
	Ctl      string            `json:"ctl,omitempty"` // request, granted, denied, ended
	Why      string            `json:"why,omitempty"`
	Input    *Input            `json:"input,omitempty"`
}

type Peer struct {
	ip   netip.Addr
	host string
	user string
	conn *websocket.Conn
	out  chan []byte
	p    Presence
}

type App struct {
	dir     string
	verbose bool
	store   *Store
	media   *Media

	mu         sync.Mutex
	cfg        Config
	ts         *tsnet.Server
	udp        net.PacketConn
	ctx        context.Context
	cancel     context.CancelFunc
	status     string // setup, joining, waiting, online
	access     *accessView
	cancelJoin context.CancelFunc
	lastErr    string
	selfIP     netip.Addr
	me         Presence
	peers      map[netip.Addr]*Peer
	dialing    map[netip.Addr]bool
	ui         *uiConn
	control    controlState
}

func NewApp(dir string, verbose bool) (*App, error) {
	a := &App{dir: dir, verbose: verbose, status: "setup", peers: map[netip.Addr]*Peer{}, dialing: map[netip.Addr]bool{}}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	var err error
	if a.store, err = OpenStore(dir); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err == nil {
		err = json.Unmarshal(b, &a.cfg)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	a.me = Presence{Name: a.cfg.Name, Pub: a.store.Pub}
	a.media = NewMedia(a)
	return a, nil
}

func (a *App) Close() {
	a.endControl("UnderTalk closed")
	a.cancel()
	a.media.Close()
	a.mu.Lock()
	ts := a.ts
	a.mu.Unlock()
	if ts != nil {
		ts.Close()
	}
}

var notHost = regexp.MustCompile(`[^a-z0-9]+`)

// Join connects to the private network. With no key, and no earlier approval,
// it asks for access and waits for an admin's answer in UnderTail. Keys are
// never saved by UnderTalk.
func (a *App) Join(authKey string) {
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	a.mu.Lock()
	if a.status != "setup" {
		a.mu.Unlock()
		return
	}
	a.status, a.lastErr, a.cancelJoin = "joining", "", cancel
	cfg := a.cfg
	a.mu.Unlock()
	a.pushState()

	fail := func(ts *tsnet.Server, err error) {
		if ts != nil {
			ts.Close()
		}
		if a.ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		a.status, a.lastErr, a.access = "setup", err.Error(), nil
		a.mu.Unlock()
		a.pushState()
	}
	var ts *tsnet.Server
	for {
		ts = &tsnet.Server{
			Dir:        filepath.Join(a.dir, "net"),
			Hostname:   hostPrefix + strings.Trim(notHost.ReplaceAllString(strings.ToLower(cfg.Name), "-"), "-"),
			ControlURL: cfg.Control,
			AuthKey:    authKey,
			UserLogf:   func(string, ...any) {},
		}
		if a.verbose {
			ts.Logf, ts.UserLogf = log.Printf, log.Printf
		}
		again, err := a.waitAccess(ctx, ts, cfg, authKey != "")
		if err != nil {
			fail(ts, err)
			return
		}
		if !again {
			break
		}
		ts.Close() // Headscale forgets a waiting device, so start over with a new code
	}
	upCtx, upCancel := context.WithTimeout(ctx, 30*time.Second)
	defer upCancel()
	st, err := ts.Up(upCtx)
	if err != nil {
		fail(ts, err)
		return
	}
	a.clearRequest()
	if len(st.TailscaleIPs) == 0 {
		fail(ts, errors.New("the server gave this PC no address"))
		return
	}
	ip := st.TailscaleIPs[0]
	ln, err := ts.Listen("tcp", ":"+port)
	if err != nil {
		fail(ts, err)
		return
	}
	udp, err := ts.ListenPacket("udp", net.JoinHostPort(ip.String(), port))
	if err != nil {
		fail(ts, err)
		return
	}
	a.mu.Lock()
	a.ts, a.udp, a.selfIP, a.status, a.access, a.cancelJoin = ts, udp, ip, "online", nil, nil
	a.mu.Unlock()
	a.pushState()

	mux := http.NewServeMux()
	mux.HandleFunc("/link", a.acceptLink)
	mux.HandleFunc("/screen", a.acceptScreen)
	go http.Serve(ln, mux)
	go a.media.readVoice(udp)
	a.discover()
}

// discover links to every online UnderTalk node on the network. Of each pair,
// the lower address dials.
func (a *App) discover() {
	lc, err := a.ts.LocalClient()
	if err != nil {
		log.Print(err)
		return
	}
	for {
		if st, err := lc.Status(a.ctx); err == nil {
			for _, p := range st.Peer {
				if !p.Online || !strings.HasPrefix(p.HostName, hostPrefix) || len(p.TailscaleIPs) == 0 {
					continue
				}
				ip := p.TailscaleIPs[0]
				a.mu.Lock()
				skip := a.selfIP.Compare(ip) >= 0 || a.peers[ip] != nil || a.dialing[ip]
				if !skip {
					a.dialing[ip] = true
				}
				a.mu.Unlock()
				if !skip {
					go a.dialLink(ip)
				}
			}
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (a *App) dialWS(ip netip.Addr, path string) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://"+net.JoinHostPort(ip.String(), port)+path,
		&websocket.DialOptions{HTTPClient: a.ts.HTTPClient()})
	return c, err
}

func (a *App) dialLink(ip netip.Addr) {
	c, err := a.dialWS(ip, "/link")
	a.mu.Lock()
	delete(a.dialing, ip)
	a.mu.Unlock()
	if err != nil {
		return
	}
	a.runLink(ip, c)
}

func remoteIP(r *http.Request) netip.Addr {
	ap, _ := netip.ParseAddrPort(r.RemoteAddr)
	return ap.Addr().Unmap()
}

func (a *App) acceptLink(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r)
	if r.Header.Get("Origin") != "" || !ip.IsValid() || ip.Compare(a.selfIP) >= 0 {
		http.Error(w, "no", http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	a.runLink(ip, c)
}

// runLink owns one peer's connection until it drops.
func (a *App) runLink(ip netip.Addr, c *websocket.Conn) {
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()

	p := &Peer{ip: ip, conn: c, out: make(chan []byte, 256)}
	if lc, err := a.ts.LocalClient(); err == nil {
		if who, err := lc.WhoIs(ctx, netip.AddrPortFrom(ip, 1).String()); err == nil {
			p.host = who.Node.ComputedName
			if who.UserProfile != nil {
				p.user = who.UserProfile.LoginName
			}
		}
	}
	a.mu.Lock()
	if old := a.peers[ip]; old != nil {
		old.conn.CloseNow() // a reconnect replaces the stale link
	}
	a.peers[ip] = p
	me := a.me
	a.mu.Unlock()
	defer a.dropPeer(p)

	go func() {
		defer c.CloseNow()
		ping := time.NewTicker(8 * time.Second)
		defer ping.Stop()
		for {
			wctx, done := context.WithTimeout(ctx, 10*time.Second)
			var err error
			select {
			case <-ctx.Done():
				done()
				return
			case b := <-p.out:
				err = c.Write(wctx, websocket.MessageText, b)
			case <-ping.C:
				err = c.Ping(wctx)
			}
			done()
			if err != nil {
				return
			}
		}
	}()
	p.send(Wire{T: "presence", Presence: &me})
	p.send(Wire{T: "have", Have: a.store.Have()})

	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		var w Wire
		if json.Unmarshal(b, &w) == nil {
			a.onWire(p, &w)
		}
	}
}

// send queues without blocking. A peer that stops reading is cut off and
// will resync when it reconnects.
func (p *Peer) send(w Wire) {
	b, _ := json.Marshal(w)
	select {
	case p.out <- b:
	default:
		go p.conn.CloseNow()
	}
}

func (a *App) dropPeer(p *Peer) {
	a.mu.Lock()
	current := a.peers[p.ip] == p
	if current {
		delete(a.peers, p.ip)
	}
	a.mu.Unlock()
	if !current {
		return
	}
	a.media.releaseSlot(p.ip)
	a.controlPeerGone(p.ip)
	a.pushState()
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (a *App) onWire(p *Peer, w *Wire) {
	switch w.T {
	case "presence":
		if w.Presence == nil {
			return
		}
		w.Presence.Name = clip(w.Presence.Name, 32)
		a.mu.Lock()
		stopped := p.p.Share.On && !w.Presence.Share.On
		p.p = *w.Presence
		a.mu.Unlock()
		if stopped {
			a.viewerControlEnded(p.ip, "The share ended")
		}
		a.media.syncVoice()
		a.pushState()
	case "have":
		missing := a.store.Missing(w.Have)
		for len(missing) > 0 {
			n := min(len(missing), 100)
			p.send(Wire{T: "msgs", Msgs: missing[:n]})
			missing = missing[n:]
		}
	case "msgs":
		added, gap := a.store.Add(w.Msgs)
		if gap {
			p.send(Wire{T: "have", Have: a.store.Have()})
		}
		if len(added) > 0 {
			a.toUI(map[string]any{"t": "msgs", "msgs": added})
		}
	case "ctl":
		a.onControl(p, w.Ctl, clip(w.Why, 200))
	case "input":
		if w.Input != nil {
			a.onInput(p.ip, w.Input)
		}
	}
}

func (a *App) broadcast(w Wire) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.peers {
		p.send(w)
	}
}

// setPresence changes our own state and tells everyone.
func (a *App) setPresence(f func(*Presence)) {
	a.mu.Lock()
	f(&a.me)
	me := a.me
	a.mu.Unlock()
	a.media.syncVoice()
	a.broadcast(Wire{T: "presence", Presence: &me})
	a.pushState()
}

func (a *App) peer(ip netip.Addr) *Peer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.peers[ip]
}

func (a *App) pushState() {
	a.mu.Lock()
	type peerView struct {
		IP   string `json:"ip"`
		Host string `json:"host"`
		User string `json:"user"`
		Slot int    `json:"slot"`
		Presence
	}
	ps := []peerView{}
	for _, p := range a.peers {
		if p.p.Pub != "" {
			ps = append(ps, peerView{p.ip.String(), p.host, p.user, a.media.slotOf(p.ip), p.p})
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].IP < ps[j].IP })
	st := map[string]any{"t": "state", "status": a.status, "error": a.lastErr, "me": a.me, "ip": a.selfIP.String(),
		"server": cmp.Or(a.cfg.Control, defaultControl), "access": a.access, "peers": ps, "channels": channels, "rooms": rooms, "control": a.control.view(),
		"viewers": a.media.viewerIPs(), "watching": a.media.watchViews(), "canBeControlled": injectorSupported}
	ui := a.ui
	a.mu.Unlock()
	if ui != nil {
		ui.send(st)
	}
}

func (a *App) toUI(v any) {
	a.mu.Lock()
	ui := a.ui
	a.mu.Unlock()
	if ui != nil {
		ui.send(v)
	}
}
