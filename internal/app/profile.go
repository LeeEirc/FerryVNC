// Package app holds the application policies shared by FerryVNC interfaces.
package app

import (
	"github.com/LeeEirc/FerryVNC/internal/config"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/session"
)

const FavoritesFile = "favorites.json"

// Password deliberately has no place in the persisted schema.
type Profile struct {
	Host, Port, User  string
	TLS, Files        bool
	ViewOnly          bool         `json:",omitempty"`
	AutoReconnect     bool         `json:",omitempty"`
	SeparateDownloads bool         `json:",omitempty"`
	Proxy             proxy.Config `json:",omitzero"`
}

func (p Profile) Address() (string, error) {
	return proxy.Address(p.Host, p.Port)
}

// Validate checks a favorite without asking for either password.
func (p Profile) Validate() error {
	if _, err := p.Address(); err != nil {
		return err
	}
	_, err := p.Proxy.Gateway()
	return err
}

// Normalized also handles favorites saved before file options were dependent.
func (p Profile) Normalized() Profile {
	p.Files = p.Files && !p.ViewOnly
	p.SeparateDownloads = p.SeparateDownloads && p.Files
	return p
}

// ReviewKey matches pending file operations across manual and automatic retries.
func (p Profile) ReviewKey() Profile {
	p.AutoReconnect = false
	return p.Normalized()
}

// Connection validates the settings and builds session-only options.
func (p Profile) Connection(password, proxyPassword string) (string, session.Options, error) {
	address, err := p.Address()
	if err != nil {
		return "", session.Options{}, err
	}
	dial, err := p.Proxy.Dialer(proxyPassword)
	if err != nil {
		return "", session.Options{}, err
	}
	p = p.Normalized()
	return address, session.Options{
		Dial: dial, User: p.User, Password: password, RequireTLS: p.TLS,
		ViewOnly: p.ViewOnly, Files: p.Files, SeparateDownloads: p.SeparateDownloads,
	}, nil
}

func LoadProfiles() ([]Profile, error) {
	var profiles []Profile
	err := config.Load(FavoritesFile, &profiles)
	for i := range profiles {
		profiles[i] = profiles[i].Normalized()
	}
	return profiles, err
}

func SaveProfiles(profiles []Profile) error {
	return config.Save(FavoritesFile, profiles)
}
