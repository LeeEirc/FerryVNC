// Package app holds the application policies shared by FerryVNC interfaces.
package app

import (
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/config"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
)

const FavoritesFile = "favorites.json"

// Password deliberately has no place in the persisted schema.
type Profile struct {
	Name              string `json:",omitempty"`
	Host, Port, User  string
	Auth              rfb.AuthMode `json:",omitempty"`
	RememberPassword  bool         `json:",omitempty"`
	TLS, Files        bool
	ViewOnly          bool         `json:",omitempty"`
	AutoReconnect     bool         `json:",omitempty"`
	SeparateDownloads bool         `json:",omitempty"`
	Proxy             proxy.Config `json:",omitzero"`
}

func (p Profile) Address() (string, error) {
	return proxy.Address(p.Host, p.Port)
}

// DisplayName also works for favorites saved before names were supported.
func (p Profile) DisplayName() string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return p.DisplayAddress()
}

// DisplayAddress keeps even an invalid saved endpoint visible for editing.
func (p Profile) DisplayAddress() string {
	address, err := p.Address()
	if err != nil {
		return p.Host + " · " + p.Port
	}
	return address
}

// Validate checks a favorite without asking for either password.
func (p Profile) Validate() error {
	if _, err := p.Address(); err != nil {
		return err
	}
	if err := p.Auth.Validate(p.TLS, p.User); err != nil {
		return err
	}
	_, err := p.Proxy.Gateway()
	return err
}

// Normalized also handles favorites saved before file options were dependent.
func (p Profile) Normalized() Profile {
	p.Name = strings.TrimSpace(p.Name)
	p.Files = p.Files && !p.ViewOnly
	p.SeparateDownloads = p.SeparateDownloads && p.Files
	return p
}

// Password storage preferences do not distinguish two
// otherwise identical saved connections.
func (p Profile) favoriteKey() Profile {
	p.RememberPassword = false
	return p.Normalized()
}

// ReviewKey matches pending file operations across manual and automatic retries.
func (p Profile) ReviewKey() Profile {
	p.Name = ""
	p.AutoReconnect = false
	return p.favoriteKey()
}

// Connection validates the settings and builds session-only options.
func (p Profile) Connection(password, proxyPassword string) (string, session.Options, error) {
	address, err := p.Address()
	if err != nil {
		return "", session.Options{}, err
	}
	if err := p.Auth.Validate(p.TLS, p.User); err != nil {
		return "", session.Options{}, err
	}
	dial, err := p.Proxy.Dialer(proxyPassword)
	if err != nil {
		return "", session.Options{}, err
	}
	p = p.Normalized()
	return address, session.Options{
		Dial: dial, User: p.User, Password: password, Auth: p.Auth, RequireTLS: p.TLS,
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
