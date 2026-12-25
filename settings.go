package main

import (
	"github.com/LeeEirc/FerryVNC/internal/config"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
)

const favoritesFile = "favorites.json"

// Password deliberately has no place in the persisted schema.
type profile struct {
	Host, Port, User  string
	TLS, Files        bool
	ViewOnly          bool         `json:",omitempty"`
	AutoReconnect     bool         `json:",omitempty"`
	SeparateDownloads bool         `json:",omitempty"`
	Proxy             proxy.Config `json:",omitzero"`
}

func (p profile) address() (string, error) {
	return proxy.Address(p.Host, p.Port)
}

func loadProfiles() ([]profile, error) {
	var profiles []profile
	err := config.Load(favoritesFile, &profiles)
	return profiles, err
}

func saveProfiles(profiles []profile) error {
	return config.Save(favoritesFile, profiles)
}
