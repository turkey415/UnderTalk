package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

// The browser window does capture, echo cancellation, encoding and playback.
// It has one WebRTC connection, to this process on the same PC. Media.go moves
// the packets between that connection and the private network:
//   voice:  UDP to everyone in the same room
//   screen and camera: one TCP stream per viewer, skipping to a fresh keyframe when the
//           viewer falls behind, so delay can't build up

// maxBehind is how much video may be unacknowledged before we skip ahead.
const maxBehind = 750 << 10

type Media struct {
	a   *App
	api *webrtc.API

	mu       sync.Mutex
	pc       *webrtc.PeerConnection
	audio    [maxVoice]*outTrack
	video    [maxVideo]*outTrack
	up       map[string]*upstream // our own screen and camera, by kind
	slots    [maxVoice]netip.Addr
	viewers  map[*viewer]bool
	watching [maxVideo]*watch
}

const maxVideo = 6 // other people's screens and cameras shown at once

const (
	kindScreen = "screen"
	kindCam    = "cam"
)

// upstream is one of our own pictures, from the browser.
type upstream struct {
	ssrc    uint32
	lastPLI time.Time
}

// watch is one picture from a peer, shown on one of the window's video tracks.
type watch struct {
	ip     netip.Addr
	kind   string
	cancel context.CancelFunc
	key    chan struct{} // our window needs a keyframe from the sharer
}

func kindOf(s string) string {
	if s == kindCam {
		return kindCam
	}
	return kindScreen
}

// outTrack joins packets from changing senders into one continuous stream.
type outTrack struct {
	mu      sync.Mutex
	t       *webrtc.TrackLocalStaticRTP
	step    uint32
	ssrc    uint32
	started bool
	dSeq    uint16
	dTS     uint32
	seq     uint16
	ts      uint32
}

func (o *outTrack) write(b []byte) {
	var p rtp.Packet
	if p.Unmarshal(b) != nil {
		return
	}
	o.mu.Lock()
	if !o.started || p.SSRC != o.ssrc {
		o.dSeq = o.seq + 1 - p.SequenceNumber
		o.dTS = o.ts + o.step - p.Timestamp
		o.seq, o.ts = o.seq+1, o.ts+o.step
		o.ssrc, o.started = p.SSRC, true
	} else if o.step == 3000 && int16(p.SequenceNumber+o.dSeq-o.seq) > 1 && isKeyframe(p.Payload) {
		// The sharer skipped ahead for us. That is not loss, so close the gap.
		o.dSeq = o.seq + 1 - p.SequenceNumber
	}
	p.SequenceNumber += o.dSeq
	p.Timestamp += o.dTS
	if int16(p.SequenceNumber-o.seq) > 0 {
		o.seq, o.ts = p.SequenceNumber, p.Timestamp
	}
	o.mu.Unlock()
	p.Extension, p.Extensions = false, nil // IDs belong to the sender's browser
	p.CSRC = nil
	_ = o.t.WriteRTP(&p)
}

// restart makes the next packet begin a new run, even from the same sender.
func (o *outTrack) restart() {
	o.mu.Lock()
	o.started = false
	o.mu.Unlock()
}

func NewMedia(a *App) *Media {
	m := &Media{a: a, viewers: map[*viewer]bool{}, up: map[string]*upstream{kindScreen: {}, kindCam: {}}}
	me := &webrtc.MediaEngine{}
	opus := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
	vp8 := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000,
		RTCPFeedback: []webrtc.RTCPFeedback{{Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}}}
	must(me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: opus, PayloadType: 111}, webrtc.RTPCodecTypeAudio))
	must(me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: vp8, PayloadType: 96}, webrtc.RTPCodecTypeVideo))
	ir := &interceptor.Registry{}
	must(webrtc.RegisterDefaultInterceptors(me, ir))
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true) // works with no network at all
	m.api = webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))

	for i := range m.audio {
		t, err := webrtc.NewTrackLocalStaticRTP(opus, "a", "slot"+strconv.Itoa(i))
		must(err)
		m.audio[i] = &outTrack{t: t, step: 960}
	}
	for i := range m.video {
		t, err := webrtc.NewTrackLocalStaticRTP(vp8, "v", "video"+strconv.Itoa(i))
		must(err)
		m.video[i] = &outTrack{t: t, step: 3000}
	}
	return m
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func (m *Media) ClosePC() {
	m.mu.Lock()
	pc := m.pc
	m.pc = nil
	for _, u := range m.up {
		u.ssrc = 0
	}
	m.mu.Unlock()
	if pc != nil {
		pc.Close()
	}
}

func (m *Media) Close() {
	m.UnwatchAll()
	m.CloseViewers("")
	m.ClosePC()
}

// Offer answers the window's WebRTC offer. camMid names the part of it that
// carries our camera; the other incoming video is our screen.
func (m *Media) Offer(sdp, camMid string) (string, error) {
	m.ClosePC()
	pc, err := m.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			pc.Close()
		}
	}()
	sendOnly := webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}
	for _, o := range m.audio {
		tr, err := pc.AddTransceiverFromTrack(o.t, sendOnly)
		if err != nil {
			return "", err
		}
		go drain(tr.Sender(), nil)
	}
	for i, o := range m.video {
		tr, err := pc.AddTransceiverFromTrack(o.t, sendOnly)
		if err != nil {
			return "", err
		}
		go drain(tr.Sender(), func() { m.askRemoteKeyframe(i) })
	}
	pc.OnTrack(func(t *webrtc.TrackRemote, rx *webrtc.RTPReceiver) {
		if t.Kind() == webrtc.RTPCodecTypeAudio {
			m.readMic(t)
		} else {
			kind := kindScreen
			for _, tr := range pc.GetTransceivers() {
				if tr.Receiver() == rx && tr.Mid() == camMid {
					kind = kindCam
				}
			}
			m.mu.Lock()
			m.up[kind].ssrc = uint32(t.SSRC())
			m.mu.Unlock()
			m.keyframe(kind, true)
			m.readVideo(t, kind)
		}
	})
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		return "", err
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(ans); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		return "", fmt.Errorf("timed out")
	}
	m.mu.Lock()
	m.pc = pc
	m.mu.Unlock()
	ok = true
	return pc.LocalDescription().SDP, nil
}

// drain reads the browser's feedback, which also drives resends.
func drain(s *webrtc.RTPSender, onPLI func()) {
	for {
		ps, _, err := s.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range ps {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if onPLI != nil {
					onPLI()
				}
			}
		}
	}
}

// ---------- voice ----------

func (m *Media) readMic(t *webrtc.TrackRemote) {
	buf := make([]byte, 1500)
	for {
		n, _, err := t.Read(buf)
		if err != nil {
			return
		}
		m.a.mu.Lock()
		room, muted, udp := m.a.me.Voice, m.a.me.Muted, m.a.udp
		var to []netip.Addr
		if room != "" && !muted && udp != nil {
			for ip, p := range m.a.peers {
				if p.p.Voice == room {
					to = append(to, ip)
				}
			}
		}
		m.a.mu.Unlock()
		for _, ip := range to {
			_, _ = udp.WriteTo(buf[:n], net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 7447)))
		}
	}
}

func (m *Media) readVoice(c net.PacketConn) {
	buf := make([]byte, 1500)
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			if m.a.ctx.Err() == nil {
				log.Print("voice: ", err)
			}
			return
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		// Only people in our room have a slot, so everyone else is ignored.
		if i := m.slotOf(ua.AddrPort().Addr().Unmap()); i >= 0 {
			m.audio[i].write(buf[:n])
		}
	}
}

// slotOf returns which of the window's audio tracks carries this peer, or -1.
func (m *Media) slotOf(ip netip.Addr) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.slots {
		if s == ip && ip.IsValid() {
			return i
		}
	}
	return -1
}

func (m *Media) releaseSlot(ip netip.Addr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.slots {
		if s == ip {
			m.slots[i] = netip.Addr{}
		}
	}
}

// syncVoice matches audio tracks to the people in our room.
func (m *Media) syncVoice() {
	m.a.mu.Lock()
	defer m.a.mu.Unlock()
	in := map[netip.Addr]bool{}
	if m.a.me.Voice != "" {
		for ip, p := range m.a.peers {
			in[ip] = p.p.Voice == m.a.me.Voice
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.slots {
		if in[s] {
			delete(in, s)
		} else {
			m.slots[i] = netip.Addr{}
		}
	}
	for ip, yes := range in {
		for i := range m.slots {
			if yes && !m.slots[i].IsValid() {
				m.slots[i] = ip
				break
			}
		}
	}
}

// ---------- our screen and camera, out to viewers ----------

type viewer struct {
	kind   string
	ip     netip.Addr
	c      *websocket.Conn
	q      chan []byte
	wait   bool // skip until the next keyframe
	behind atomic.Int64
}

func isKeyframe(p []byte) bool {
	var v codecs.VP8Packet
	b, err := v.Unmarshal(p)
	return err == nil && v.S == 1 && v.PID == 0 && len(b) > 0 && b[0]&1 == 0
}

func (m *Media) readVideo(t *webrtc.TrackRemote, kind string) {
	var filler uint16
	for {
		p, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		if len(p.Payload) == 0 {
			filler++ // bandwidth probing, not picture; don't leave a gap that looks like loss
			continue
		}
		p.SequenceNumber -= filler
		p.Extension, p.Extensions, p.PaddingSize, p.Padding = false, nil, 0, false
		b, err := p.Marshal()
		if err != nil {
			continue
		}
		key := isKeyframe(p.Payload)
		needKey, slow := false, false
		m.mu.Lock()
		for v := range m.viewers {
			if v.kind != kind {
				continue
			}
			if v.wait && !key {
				needKey = true
				continue
			}
			if v.behind.Load() > maxBehind {
				v.wait, slow = true, true
				continue
			}
			select {
			case v.q <- b:
				v.wait = false
				v.behind.Add(int64(len(b)))
			default:
				v.wait, slow = true, true
			}
		}
		m.mu.Unlock()
		if needKey {
			m.keyframe(kind, false)
		}
		if slow {
			m.a.toUI(map[string]any{"t": "slow", "kind": kind}) // the window lowers its bitrate
		}
	}
}

// keyframe asks our browser for a full picture, at most twice a second.
func (m *Media) keyframe(kind string, force bool) {
	m.mu.Lock()
	pc, u := m.pc, m.up[kind]
	if pc == nil || u.ssrc == 0 || (!force && time.Since(u.lastPLI) < 500*time.Millisecond) {
		m.mu.Unlock()
		return
	}
	u.lastPLI = time.Now()
	ssrc := u.ssrc
	m.mu.Unlock()
	_ = pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}})
}

func (m *Media) acceptable(ip netip.Addr, kind string) bool {
	m.a.mu.Lock()
	defer m.a.mu.Unlock()
	on := m.a.me.Share.On
	if kind == kindCam {
		on = m.a.me.Cam
	}
	return on && m.a.peers[ip] != nil
}

func (a *App) acceptScreen(w http.ResponseWriter, r *http.Request) {
	m, ip, kind := a.media, remoteIP(r), kindOf(r.URL.Query().Get("kind"))
	if r.Header.Get("Origin") != "" || !m.acceptable(ip, kind) {
		http.Error(w, "not sharing", http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	v := &viewer{kind: kind, ip: ip, c: c, q: make(chan []byte, 2048), wait: true}
	m.mu.Lock()
	m.viewers[v] = true
	m.mu.Unlock()
	if !m.acceptable(ip, kind) { // the share may have ended meanwhile
		c.CloseNow()
	}
	a.pushState()
	m.keyframe(kind, false)
	ctx, cancel := context.WithCancel(a.ctx)
	go func() {
		defer c.CloseNow()
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-v.q:
				wctx, done := context.WithTimeout(ctx, 15*time.Second)
				err := c.Write(wctx, websocket.MessageBinary, b)
				done()
				if err != nil {
					return
				}
			}
		}
	}()
	// The viewer sends back byte counts it has received, or "k" for a keyframe.
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			break
		}
		if string(b) == "k" {
			m.keyframe(kind, false)
		} else if n, err := strconv.ParseUint(string(b), 10, 31); err == nil {
			v.behind.Add(-int64(n))
		}
	}
	cancel()
	m.mu.Lock()
	delete(m.viewers, v)
	m.mu.Unlock()
	if kind == kindScreen && !m.isViewer(ip) {
		a.controlPeerGone(ip)
	}
	a.pushState()
}

// CloseViewers ends one of our pictures for everyone, or both if kind is "".
func (m *Media) CloseViewers(kind string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for v := range m.viewers {
		if kind == "" || v.kind == kind {
			go v.c.CloseNow()
		}
	}
}

func (m *Media) viewerIPs() map[string][]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]string{kindScreen: {}, kindCam: {}}
	for v := range m.viewers {
		if ip := v.ip.String(); !slices.Contains(out[v.kind], ip) {
			out[v.kind] = append(out[v.kind], ip)
		}
	}
	return out
}

// isViewer reports whether a peer is watching our screen.
func (m *Media) isViewer(ip netip.Addr) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for v := range m.viewers {
		if v.ip == ip && v.kind == kindScreen {
			return true
		}
	}
	return false
}

// ---------- other people's screens and cameras, in to our window ----------

func (m *Media) askRemoteKeyframe(slot int) {
	m.mu.Lock()
	w := m.watching[slot]
	m.mu.Unlock()
	if w != nil {
		select {
		case w.key <- struct{}{}:
		default:
		}
	}
}

type watchView struct {
	Peer string `json:"peer"`
	Kind string `json:"kind"`
	Slot int    `json:"slot"`
}

func (m *Media) watchViews() []watchView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []watchView{}
	for i, w := range m.watching {
		if w != nil {
			out = append(out, watchView{w.ip.String(), w.kind, i})
		}
	}
	return out
}

// Watch shows a peer's screen or camera on a free video track, if there is one.
func (m *Media) Watch(ip netip.Addr, kind string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	free := -1
	for i, w := range m.watching {
		if w == nil {
			if free < 0 {
				free = i
			}
		} else if w.ip == ip && w.kind == kind {
			return
		}
	}
	if free < 0 || !ip.IsValid() {
		return
	}
	ctx, cancel := context.WithCancel(m.a.ctx)
	w := &watch{ip: ip, kind: kind, cancel: cancel, key: make(chan struct{}, 1)}
	m.watching[free] = w
	go func() {
		m.receive(ctx, w, m.video[free])
		cancel()
		m.mu.Lock()
		if m.watching[free] == w {
			m.watching[free] = nil
		}
		m.mu.Unlock()
		if kind == kindScreen {
			m.a.viewerControlEnded(ip, "The share ended")
		}
		m.a.pushState()
	}()
}

func (m *Media) Unwatch(ip netip.Addr, kind string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.watching {
		if w != nil && w.ip == ip && w.kind == kind {
			w.cancel() // the slot is freed once the old stream has stopped
		}
	}
}

func (m *Media) UnwatchAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.watching {
		if w != nil {
			w.cancel()
		}
	}
}

// receive copies one picture to the window until either side stops it.
func (m *Media) receive(ctx context.Context, w *watch, out *outTrack) {
	if m.a.peer(w.ip) == nil {
		return
	}
	c, err := m.a.dialWS(w.ip, "/screen?kind="+w.kind)
	if err != nil {
		return
	}
	defer c.CloseNow()
	out.restart()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				c.CloseNow()
				return
			case <-w.key:
				_ = c.Write(ctx, websocket.MessageText, []byte("k"))
			}
		}
	}()
	got := 0
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		out.write(b)
		if got += len(b); got > 32<<10 {
			if c.Write(ctx, websocket.MessageText, []byte(strconv.Itoa(got))) != nil {
				return
			}
			got = 0
		}
	}
}
