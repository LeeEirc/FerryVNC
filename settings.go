package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Password deliberately has no place in the persisted schema.
type profile struct {
	Host, Port, User string
	TLS, Files       bool
}

func (p profile) address() (string, error) {
	host := strings.TrimSpace(p.Host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" || strings.ContainsAny(host, " /\t\n[]") {
		return "", errors.New("请输入主机名或 IP 地址")
	}
	if strings.Contains(host, ":") && net.ParseIP(strings.SplitN(host, "%", 2)[0]) == nil {
		return "", errors.New("请在端口栏单独填写端口")
	}
	port, err := strconv.ParseUint(p.Port, 10, 16)
	if err != nil || port == 0 {
		return "", errors.New("端口应在 1 到 65535 之间")
	}
	return net.JoinHostPort(host, p.Port), nil
}

func settingsFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "FerryVNC", "favorites.json"), nil
}

func loadProfiles() ([]profile, error) {
	name, err := settingsFile()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var profiles []profile
	err = json.Unmarshal(b, &profiles)
	return profiles, err
}

func saveProfiles(profiles []profile) error {
	name, err := settingsFile()
	if err != nil {
		return err
	}
	dir := filepath.Dir(name)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "favorites-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(profiles)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), name)
}
