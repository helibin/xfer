package config

import "testing"

func TestLiteralDestinationOwnership(t *testing.T) {
	base := Policy{ID: "a", Enabled: true, Source: "source1", Repositories: []string{"team/api"}, Destinations: []Destination{{Target: "target", StripPrefix: "team/", Prefix: "mirror/"}}}
	other := base
	other.ID = "b"
	other.Source = "source2"
	c := Config{Policies: []Policy{base, other}}
	if validateKnownMappings(&c) == nil {
		t.Fatal("conflict accepted")
	}
	c.Policies[0].Include = []string{"stable"}
	c.Policies[1].Include = []string{"canary"}
	if err := validateKnownMappings(&c); err != nil {
		t.Fatal(err)
	}
	c.Policies[1].Include = []string{"stable"}
	if validateKnownMappings(&c) == nil {
		t.Fatal("same tag conflict accepted")
	}
}

func TestWildcardDestinationOwnership(t *testing.T) {
	a := Policy{Enabled: true, Source: "s1", Repositories: []string{"team/**"}, Include: []string{"stable"}, Destinations: []Destination{{Target: "t", StripPrefix: "team/", Prefix: "mirror/"}}}
	b := a
	b.Source = "s2"
	c := Config{Policies: []Policy{a, b}}
	if validateKnownMappings(&c) == nil {
		t.Fatal("identical wildcard ownership accepted")
	}
	c.Policies[1].Include = []string{"canary"}
	if err := validateKnownMappings(&c); err != nil {
		t.Fatal(err)
	}
	c.Policies[1].Include = []string{"stable"}
	c.Policies[1].Repositories = []string{"other/**"}
	c.Policies[1].Destinations = []Destination{{Target: "t", StripPrefix: "other/", Prefix: "mirror/"}}
	if validateKnownMappings(&c) == nil {
		t.Fatal("equivalent mapped wildcard ownership accepted")
	}
}
