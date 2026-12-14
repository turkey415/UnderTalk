package main

import (
	"bufio"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxText = 4000

// Message is a chat message signed by its author, so any peer can pass it on
// to someone who was offline without being able to change it.
type Message struct {
	Pub     string `json:"pub"`
	Seq     uint64 `json:"seq"` // 1, 2, 3... per author
	TS      int64  `json:"ts"`  // Unix milliseconds
	Channel string `json:"channel"`
	Name    string `json:"name"`
	Text    string `json:"text"`
	Sig     string `json:"sig"`
}

func (m *Message) signed() []byte {
	b, _ := json.Marshal([]any{"undertalk-msg-1", m.Pub, m.Seq, m.TS, m.Channel, m.Name, m.Text})
	return b
}

func (m *Message) valid() bool {
	pub, err := base64.RawURLEncoding.DecodeString(m.Pub)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(m.Sig)
	return err == nil && len(m.Text) <= maxText && len(m.Name) <= 64 && len(m.Channel) <= 32 &&
		ed25519.Verify(pub, m.signed(), sig)
}

// Store keeps the history in memory and in an append-only file.
type Store struct {
	mu   sync.Mutex
	key  ed25519.PrivateKey
	Pub  string
	f    *os.File
	msgs []*Message
	have map[string]uint64
}

func OpenStore(dir string) (*Store, error) {
	s := &Store{have: map[string]uint64{}}
	kp := filepath.Join(dir, "identity.key")
	seed, err := os.ReadFile(kp)
	if errors.Is(err, os.ErrNotExist) {
		_, k, e := ed25519.GenerateKey(nil)
		if e != nil {
			return nil, e
		}
		seed = k.Seed()
		err = os.WriteFile(kp, seed, 0o600)
	}
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New(kp + " is damaged")
	}
	s.key = ed25519.NewKeyFromSeed(seed)
	s.Pub = base64.RawURLEncoding.EncodeToString(s.key.Public().(ed25519.PublicKey))

	s.f, err = os.OpenFile(filepath.Join(dir, "messages.jsonl"), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(s.f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		m := &Message{}
		if json.Unmarshal(sc.Bytes(), m) == nil && m.valid() && m.Seq == s.have[m.Pub]+1 {
			s.msgs = append(s.msgs, m)
			s.have[m.Pub] = m.Seq
		}
	}
	return s, sc.Err()
}

func (s *Store) append(m *Message) error {
	b, _ := json.Marshal(m)
	if _, err := s.f.Write(append(b, '\n')); err != nil {
		return err
	}
	s.msgs = append(s.msgs, m)
	s.have[m.Pub] = m.Seq
	return nil
}

func (s *Store) Say(channel, name, text string) (*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &Message{Pub: s.Pub, Seq: s.have[s.Pub] + 1, TS: time.Now().UnixMilli(), Channel: channel, Name: name, Text: text}
	m.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(s.key, m.signed()))
	if !m.valid() {
		return nil, errors.New("message is too long")
	}
	return m, s.append(m)
}

// Add keeps messages that are genuine and next in their author's sequence.
// gap reports that something earlier is missing.
func (s *Store) Add(in []*Message) (added []*Message, gap bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range in {
		if m == nil || m.Seq <= s.have[m.Pub] || !m.valid() {
			continue
		}
		if m.Seq != s.have[m.Pub]+1 {
			gap = true
			continue
		}
		if s.append(m) == nil {
			added = append(added, m)
		}
	}
	return
}

func (s *Store) Have() map[string]uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := make(map[string]uint64, len(s.have))
	for k, v := range s.have {
		h[k] = v
	}
	return h
}

func (s *Store) Missing(have map[string]uint64) []*Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*Message{}
	for _, m := range s.msgs {
		if m.Seq > have[m.Pub] {
			out = append(out, m)
		}
	}
	return out
}
