package app

import "testing"

func TestChangeFavorite(t *testing.T) {
	a := Profile{Host: "studio.local", Port: "5900"}
	b := Profile{Host: "build.local", Port: "5901"}
	start := []Profile{a, b}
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
