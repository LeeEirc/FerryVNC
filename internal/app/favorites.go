package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/config"
)

const FavoritesFile = "favorites.json"

// LoadProfiles migrates the old favorites array in place. Preserve any
// unrecognized fields and only replace the file once all rows have decoded.
func LoadProfiles() ([]Profile, error) {
	var rows []json.RawMessage
	if err := config.Load(FavoritesFile, &rows); err != nil || len(rows) == 0 {
		return nil, err
	}
	profiles := make([]Profile, len(rows))
	seen := make(map[string]bool, len(rows))
	changed := false
	for i, row := range rows {
		var p Profile
		if err := json.Unmarshal(row, &p); err != nil {
			return nil, err
		}
		if p.ID == "" || seen[p.ID] {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(row, &fields); err != nil {
				return nil, err
			}
			if fields == nil {
				return nil, errors.New("设备列表包含空记录")
			}
			// Only a legacy favorite should become starred. An imported
			// duplicate ID gets a fresh identity but keeps its own star.
			p.Starred = p.Starred || p.ID == ""
			p.ID = rand.Text()
			for k := range fields {
				if strings.EqualFold(k, "ID") || strings.EqualFold(k, "Starred") {
					delete(fields, k)
				}
			}
			fields["ID"], _ = json.Marshal(p.ID)
			if p.Starred {
				fields["Starred"] = json.RawMessage("true")
			}
			b, err := json.Marshal(fields)
			if err != nil {
				return nil, err
			}
			rows[i], changed = b, true
		}
		seen[p.ID] = true
		profiles[i] = p.Normalized()
	}
	if changed {
		if err := config.Save(FavoritesFile, rows); err != nil {
			return nil, err
		}
	}
	return profiles, nil
}

func SaveProfiles(profiles []Profile) error {
	return config.Save(FavoritesFile, profiles)
}

// ChangeFavorite returns a new collection. Only replace the visible list after
// persisting it succeeds. A nil previous or next means insertion or removal.
func ChangeFavorite(profiles []Profile, previous, next *Profile) ([]Profile, error) {
	i := -1
	if previous != nil {
		i = slices.IndexFunc(profiles, func(p Profile) bool {
			if previous.ID != "" {
				return p.ID == previous.ID
			}
			return p.favoriteKey() == previous.favoriteKey()
		})
		if i < 0 {
			return nil, errors.New("找不到原来的设备")
		}
	}
	if next == nil {
		if i < 0 {
			return nil, errors.New("请选择要删除的设备")
		}
		return slices.Delete(slices.Clone(profiles), i, i+1), nil
	}
	p := next.Normalized()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	key := p.favoriteKey()
	for j, other := range profiles {
		if i != j && other.favoriteKey() == key {
			return nil, errors.New("设备列表中已有相同的连接")
		}
		if i < 0 && p.ID == other.ID {
			p.ID = ""
		}
	}
	out := slices.Clone(profiles)
	// Only a successful session can set an identity. Editing an old draft
	// must neither undo a revocation nor transfer trust to a different login.
	p.Identity = ServerIdentity{}
	if i < 0 {
		if p.ID == "" {
			p.ID = rand.Text()
		}
		return append(out, p), nil
	}
	old := profiles[i]
	p.ID, p.Starred = old.ID, old.Starred
	// A successful login belongs to its endpoint and account, not just the
	// device ID. A draft can still carry the old timestamp.
	p.LastConnected = 0
	if old.SameLogin(p) {
		p.LastConnected = old.LastConnected
		p.Identity = old.Identity
		// The first frame can finish a credential write while the editor
		// is open. Only an explicit preference change comes from the draft.
		if p.RememberPassword == previous.RememberPassword {
			p.RememberPassword, p.PasswordPending = old.RememberPassword, old.PasswordPending
		}
	}
	out[i] = p
	return out, nil
}
