package app

import (
	"cmp"
	"slices"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/config"
)

type DeviceSection int

const (
	AllDevices DeviceSection = iota
	StarredDevices
	RecentDevices
)

// Devices returns a snapshot in library order, except for recent sessions.
// Equal timestamps retain their relative order, including rapid reconnects.
func Devices(profiles []Profile, section DeviceSection, query string) []Profile {
	query = strings.ToLower(strings.TrimSpace(query))
	contains := func(s string) bool { return strings.Contains(strings.ToLower(s), query) }
	var result []Profile
	for _, p := range profiles {
		if section == StarredDevices && !p.Starred || section == RecentDevices && p.LastConnected <= 0 {
			continue
		}
		if query != "" && !contains(p.Name) && !contains(p.User) && !contains(p.DisplayAddress()) {
			continue
		}
		result = append(result, p)
	}
	if section == RecentDevices {
		slices.SortStableFunc(result, func(a, b Profile) int {
			return cmp.Compare(b.LastConnected, a.LastConnected)
		})
	}
	return result
}

const listViewFile = "device-view.json"

// A missing preference defaults to the card view.
func LoadListView() (bool, error) {
	var list bool
	err := config.Load(listViewFile, &list)
	return list, err
}

func SaveListView(list bool) error {
	return config.Save(listViewFile, list)
}
