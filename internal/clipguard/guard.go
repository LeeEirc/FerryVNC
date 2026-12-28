// Package clipguard tracks session windows in other FerryVNC processes.
// It never exchanges clipboard text, credentials, addresses or process IDs.
package clipguard

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// One exclusively locked slot per application instance with open sessions.
// Slots are reused, not unlinked: the OS releases the lock even on a crash.
// Keeping the last visibility token lets a suspended instance notice a window
// that appeared and disappeared entirely between two clipboard polls.
type Guard struct {
	dir   string
	slot  *os.File
	info  os.FileInfo
	state [17]byte // visible byte followed by a random visibility token
}

type Peers struct {
	Open, Visible bool
	Epoch         string // ordered visibility tokens, including those of closed peers
}

func Open(cache string, visible bool) (*Guard, error) {
	if cache == "" {
		return nil, errors.New("clipboard coordination directory unavailable")
	}
	dir := filepath.Join(cache, "clipboard-windows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	for i := 0; ; i++ {
		path := filepath.Join(dir, strconv.Itoa(i)+".slot")
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return nil, err
		}
		ok, err := tryLock(f, true)
		if !ok {
			f.Close()
			if err != nil {
				return nil, err
			}
			continue
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, err
		}
		g := &Guard{dir: dir, slot: f, info: info}
		if err := g.publish(visible); err != nil {
			f.Close()
			return nil, err
		}
		return g, nil
	}
}

func (g *Guard) Close() { g.slot.Close() }

func (g *Guard) SetVisible(visible bool) error {
	if visible == (g.state[0] == 1) {
		return nil
	}
	return g.publish(visible)
}

func (g *Guard) publish(visible bool) error {
	next := g.state
	next[0] = 0
	if visible {
		next[0] = 1
		rand.Read(next[1:])
	}
	// Byte zero is reserved for LockFileEx. Windows enforces byte locks
	// on reads too, so the record starts outside the locked range.
	if _, err := g.slot.WriteAt(next[:], 1); err != nil {
		return err
	}
	g.state = next
	return nil
}

func (g *Guard) Peers() (Peers, error) {
	entries, err := os.ReadDir(g.dir)
	if err != nil {
		return Peers{}, err
	}
	var peers Peers
	var tokens strings.Builder
	found := false
	for _, e := range entries {
		if e.Name() == filepath.Base(g.slot.Name()) {
			// Cache cleanup can replace a file while an old inode is locked.
			info, err := e.Info()
			if err != nil {
				return Peers{}, err
			}
			found = os.SameFile(g.info, info)
			continue
		}
		if !strings.HasSuffix(e.Name(), ".slot") {
			continue
		}
		f, err := os.Open(filepath.Join(g.dir, e.Name()))
		if err != nil {
			return Peers{}, err
		}
		// Shared probes never count each other as live instances.
		free, lockErr := tryLock(f, false)
		var state [17]byte
		_, readErr := f.ReadAt(state[:], 1)
		f.Close()
		if lockErr != nil {
			return Peers{}, lockErr
		}
		if readErr != nil {
			if free && errors.Is(readErr, io.EOF) {
				continue // A process died before publishing its record.
			}
			return Peers{}, readErr
		}
		tokens.Write(state[1:])
		if !free {
			peers.Open = true
			peers.Visible = peers.Visible || state[0] != 0
		}
	}
	if !found {
		return Peers{}, errors.New("clipboard coordination slot disappeared")
	}
	peers.Epoch = tokens.String()
	return peers, nil
}
