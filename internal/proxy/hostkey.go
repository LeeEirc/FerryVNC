package proxy

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/LeeEirc/FerryVNC/internal/config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const hostFile = "ssh_hosts.json"

// HostKeyWarning ends the handshake before SSH authentication. Only an
// explicit confirmation can save this key and start a fresh handshake.
type HostKeyWarning struct {
	Address  string
	Key      ssh.PublicKey
	Previous []string
	remote   net.Addr
}

func (w *HostKeyWarning) Error() string {
	if len(w.Previous) == 0 {
		return "尚未确认 SSH 主机指纹"
	}
	return "SSH 主机指纹已变化，请重新核对"
}

type hostKeys struct {
	system ssh.HostKeyCallback
	pins   map[string]string
}

func loadHostKeys() (*hostKeys, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	check, err := knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
	if errors.Is(err, os.ErrNotExist) {
		check, err = knownhosts.New()
	}
	if err != nil {
		return nil, fmt.Errorf("无法读取 ~/.ssh/known_hosts：%w", err)
	}
	db := &hostKeys{system: check, pins: make(map[string]string)}
	if err := config.Load(hostFile, &db.pins); err != nil {
		return nil, fmt.Errorf("无法读取 SSH 信任记录：%w", err)
	}
	if db.pins == nil {
		return nil, errors.New("SSH 信任记录格式无效")
	}
	return db, nil
}

func hostKeyCallback() (ssh.HostKeyCallback, error) {
	db, err := loadHostKeys()
	if err != nil {
		return nil, err
	}
	return db.check, nil
}

func (db *hostKeys) check(address string, remote net.Addr, key ssh.PublicKey) error {
	err := db.system(address, remote, key)
	var conflict *knownhosts.KeyError
	if err != nil && !errors.As(err, &conflict) {
		return err // Revocation and invalid host certificates cannot be overridden.
	}
	w := &HostKeyWarning{Address: address, Key: key, remote: remote}
	if saved, ok := db.pins[address]; ok {
		if saved == ssh.FingerprintSHA256(key) {
			return nil
		}
		w.Previous = []string{saved}
	} else if conflict != nil {
		for _, k := range conflict.Want {
			w.Previous = append(w.Previous, ssh.FingerprintSHA256(k.Key))
		}
	} else {
		return nil // Already trusted by OpenSSH.
	}
	return w
}

var hostSave sync.Mutex

func (w *HostKeyWarning) Save() error {
	hostSave.Lock()
	defer hostSave.Unlock()
	// A user may leave the confirmation open while another connection updates the file.
	db, err := loadHostKeys()
	if err != nil {
		return err
	}
	err = db.check(w.Address, w.remote, w.Key)
	var current *HostKeyWarning
	if !errors.As(err, &current) {
		return err
	}
	if !slices.Equal(w.Previous, current.Previous) {
		return errors.New("SSH 信任记录已更新，请重新连接并核对指纹")
	}
	db.pins[w.Address] = ssh.FingerprintSHA256(w.Key)
	return config.Save(hostFile, db.pins)
}
