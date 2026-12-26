package app

import (
	"errors"
	"slices"
)

// ChangeFavorite returns a new collection. Only replace the visible list after
// persisting it succeeds. A nil previous or next means insertion or removal.
func ChangeFavorite(profiles []Profile, previous, next *Profile) ([]Profile, error) {
	i := -1
	if previous != nil {
		i = slices.Index(profiles, *previous)
		if i < 0 {
			return nil, errors.New("找不到原来的收藏")
		}
	}
	if next == nil {
		if i < 0 {
			return nil, errors.New("请选择要移除的收藏")
		}
		return slices.Delete(slices.Clone(profiles), i, i+1), nil
	}
	p := next.Normalized()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	key := p.favoriteKey()
	if j := slices.IndexFunc(profiles, func(other Profile) bool { return other.favoriteKey() == key }); j >= 0 && i != j {
		return nil, errors.New("这个连接已在收藏中")
	}
	out := slices.Clone(profiles)
	if i < 0 {
		return append(out, p), nil
	}
	out[i] = p
	return out, nil
}
