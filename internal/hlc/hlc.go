// Package hlc provides a Hybrid Logical Clock and sortable compact IDs for
// multi-device causal ordering without requiring synchronized wall clocks.
package hlc

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const alpha = "0123456789abcdefghjkmnpqrstvwxyz"

// Timestamp is an immutable HLC value serialized as
// "<wall_ms_hex12>-<counter_hex4>-<device_id>" so lexicographic sorting
// matches causal order.
type Timestamp struct {
	Wall    int64
	Counter uint16
	Device  string
}

// String formats the HLC timestamp in a lexicographically sortable form.
func (t Timestamp) String() string {
	return fmt.Sprintf("%012x-%04x-%s", t.Wall, t.Counter, sanitizeDevice(t.Device))
}

// IsZero reports whether the timestamp is empty.
func (t Timestamp) IsZero() bool { return t.Wall == 0 && t.Counter == 0 && t.Device == "" }

// Parse decodes a timestamp produced by String.
func Parse(s string) (Timestamp, error) {
	parts := strings.SplitN(s, "-", 3)
	if len(parts) != 3 {
		return Timestamp{}, fmt.Errorf("hlc: format tidak valid: %q", s)
	}
	wall, err := strconv.ParseInt(parts[0], 16, 64)
	if err != nil {
		return Timestamp{}, fmt.Errorf("hlc: wall tidak valid: %w", err)
	}
	cnt, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil {
		return Timestamp{}, fmt.Errorf("hlc: counter tidak valid: %w", err)
	}
	return Timestamp{Wall: wall, Counter: uint16(cnt), Device: parts[2]}, nil
}

// Compare orders two HLC timestamps: -1 if a < b, 0 if equal, +1 if a > b.
func Compare(a, b Timestamp) int {
	switch {
	case a.Wall < b.Wall:
		return -1
	case a.Wall > b.Wall:
		return 1
	case a.Counter < b.Counter:
		return -1
	case a.Counter > b.Counter:
		return 1
	case a.Device < b.Device:
		return -1
	case a.Device > b.Device:
		return 1
	default:
		return 0
	}
}

// CompareString compares two serialized HLC strings.
func CompareString(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	ta, errA := Parse(a)
	tb, errB := Parse(b)
	if errA != nil || errB != nil {
		if a < b {
			return -1
		}
		return 1
	}
	return Compare(ta, tb)
}

// Clock is a thread-safe HLC generator bound to one device ID.
type Clock struct {
	mu      sync.Mutex
	device  string
	last    Timestamp
	nowFunc func() int64
}

// NewClock returns a Clock for device.
func NewClock(device string) *Clock {
	return &Clock{
		device:  sanitizeDevice(device),
		nowFunc: func() int64 { return time.Now().UnixMilli() },
	}
}

// Device returns the sanitized device identifier.
func (c *Clock) Device() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.device
}

// SetDevice updates the device identifier (used when rotating device ID on restore).
func (c *Clock) SetDevice(device string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.device = sanitizeDevice(device)
}

// Seed advances the clock's last seen state without issuing a new event.
func (c *Clock) Seed(s string) {
	if s == "" {
		return
	}
	t, err := Parse(s)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if Compare(t, c.last) > 0 {
		c.last = Timestamp{Wall: t.Wall, Counter: t.Counter, Device: c.device}
	}
}

// Next issues the next monotonic timestamp for a local event.
func (c *Clock) Next() Timestamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFunc()
	if now > c.last.Wall {
		c.last = Timestamp{Wall: now, Counter: 0, Device: c.device}
	} else {
		c.last.Counter++
		if c.last.Counter == 0 {
			c.last.Wall++
		}
		c.last.Device = c.device
	}
	return c.last
}

// Observe merges a remote timestamp into the local clock so subsequent local
// events are guaranteed to happen-after the observed remote event.
func (c *Clock) Observe(remote Timestamp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFunc()
	maxWall := now
	if c.last.Wall > maxWall {
		maxWall = c.last.Wall
	}
	if remote.Wall > maxWall {
		maxWall = remote.Wall
	}
	switch {
	case maxWall == c.last.Wall && maxWall == remote.Wall:
		cnt := c.last.Counter
		if remote.Counter > cnt {
			cnt = remote.Counter
		}
		c.last = Timestamp{Wall: maxWall, Counter: cnt + 1, Device: c.device}
	case maxWall == c.last.Wall:
		c.last = Timestamp{Wall: maxWall, Counter: c.last.Counter + 1, Device: c.device}
	case maxWall == remote.Wall:
		c.last = Timestamp{Wall: maxWall, Counter: remote.Counter + 1, Device: c.device}
	default:
		c.last = Timestamp{Wall: maxWall, Counter: 0, Device: c.device}
	}
}

// NewID generates a 12-character lowercase sortable ID (time prefix + random)
// so offline devices have negligible collision risk while staying compact.
func NewID() string {
	ms := uint64(time.Now().UnixMilli())
	var out [12]byte
	// 6 chars of millisecond timestamp (~34 years wrap, sortable within era).
	for i := 5; i >= 0; i-- {
		out[i] = alpha[ms&31]
		ms >>= 5
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		ns := uint64(time.Now().UnixNano())
		for i := range rnd {
			rnd[i] = byte(ns >> (i * 8))
		}
	}
	for i := 0; i < 6; i++ {
		out[6+i] = alpha[int(rnd[i])&31]
	}
	return string(out[:])
}

// NewDeviceID generates a short human-readable device identifier.
func NewDeviceID() string {
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	b := make([]byte, 6)
	for i := 0; i < 6; i++ {
		b[i] = alpha[int(rnd[i%4]>>uint((i%2)*3))&31]
	}
	return "dev-" + string(b)
}

func sanitizeDevice(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "local"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
		if b.Len() >= 24 {
			break
		}
	}
	if b.Len() == 0 {
		return "local"
	}
	return b.String()
}
