package main

import "testing"

func TestSyTextSkipsUserData(t *testing.T) {
	x := `<UserData><EventXML><User>CONTOSO\alice</User><Address a="1">10.0.0.5</Address></EventXML></UserData>`
	if g := syText(x, "User"); g != `CONTOSO\alice` {
		t.Fatalf("User = %q", g)
	}
	if g := syText(x, "Address"); g != "10.0.0.5" {
		t.Fatalf("Address = %q", g)
	}
	if g := syText(x, "Nope"); g != "" {
		t.Fatalf("got %q", g)
	}
}
