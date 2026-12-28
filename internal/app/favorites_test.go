package app

import "testing"

func TestChangeFavorite(t *testing.T) {
	a := Profile{Host: "studio.local", Port: "5900"}
	b := Profile{Host: "build.local", Port: "5901"}
	start := []Profile{a, b}
	remember := a
	remember.RememberPassword = true
	if _, err := ChangeFavorite(start, nil, &remember); err == nil {
		t.Fatal("password preference allowed an otherwise identical favorite")
	}
	if list, err := ChangeFavorite(start, &a, &remember); err != nil || list[0] != remember {
		t.Fatal("could not opt in to password storage", err)
	}
	if _, err := ChangeFavorite(start, &a, &b); err == nil {
		t.Fatal("replaced another favorite")
	}
	next := a
	next.User = "dev"
	changed, err := ChangeFavorite(start, &a, &next)
	if err != nil || len(changed) != 2 || changed[0] != next || start[0] != a {
		t.Fatal(changed, start, err)
	}
	after, err := ChangeFavorite(changed, &next, nil)
	if err != nil || len(after) != 1 || after[0] != b || changed[0] != next {
		t.Fatal(after, changed, err)
	}
}

func TestChangeFavoritePasswordState(t *testing.T) {
	off := Profile{ID: "a", Host: "studio.local", Port: "5900"}
	pending := off
	pending.RememberPassword, pending.PasswordPending = true, true
	saved := pending
	saved.PasswordPending = false
	other := off
	other.User = "other"
	for _, tc := range []struct {
		name                           string
		previous, current, draft, want Profile
	}{
		{"write succeeded", pending, saved, pending, saved},
		{"write failed", saved, pending, saved, pending},
		{"revoked while editing", pending, off, pending, off},
		{"disable after write", pending, saved, off, off},
		{"enable", off, off, pending, pending},
		{"change login", off, saved, other, other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.draft.Name, tc.want.Name = "renamed", "renamed"
			list, err := ChangeFavorite([]Profile{tc.current}, &tc.previous, &tc.draft)
			if err != nil {
				t.Fatal(err)
			}
			if list[0] != tc.want {
				t.Fatalf("remember=%v pending=%v, want remember=%v pending=%v", list[0].RememberPassword,
					list[0].PasswordPending, tc.want.RememberPassword, tc.want.PasswordPending)
			}
		})
	}
}
