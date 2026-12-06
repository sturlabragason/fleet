package update

import (
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v1.2.4", "v1.2.3", true},
		{"v1.10.0", "v1.9.9", true},
		{"v2.0.0", "v1.99.99", true},
		{"v1.2.3", "v1.2.3", false},
		{"v1.2.3", "v1.3.0", false},
		{"v1.3.0", "v1.2.3-4-gabc-dirty", false},
		{"1.3.0", "v1.2.0", false},
		{"v1.3.0-snapshot-abc", "v1.2.0", false},
		{"v1.66.1", "v1.65.1+custom.6ef063c", true},
		{"v1.66.1", "v1.66.1+custom.6ef063c", false},
		{"v1.66.1+a", "v1.66.1+b", false},
		{"v1.66.1", "v1.65.1+", false},
		{"v1.66.1", "v1.65.1+a..b", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestAsset(t *testing.T) {
	if a := Asset("windows-arm64"); a != "fleet-windows-arm64.exe" {
		t.Errorf("windows asset = %q", a)
	}
	if a := Asset("darwin-arm64"); a != "fleet-darwin-arm64" {
		t.Errorf("darwin asset = %q", a)
	}
}

func TestEligible(t *testing.T) {
	if ok, _ := EligibleFor("v1.2.3", Channel, ""); !ok {
		t.Fatal("release build must be eligible")
	}
	for _, c := range [][2]string{
		{"v1.2.3", ""},                  // make build at a tag
		{"v1.2.3-4-gabc1234-dirty", ""}, // make build
		{"v1.2.3-4-gabc1234", Channel},  // not a tag
		{"", Channel},                   // no version
	} {
		if ok, why := EligibleFor(c[0], c[1], ""); ok || why == "" {
			t.Errorf("EligibleFor(%q, %q) = %v %q, want a reason to skip", c[0], c[1], ok, why)
		}
	}
	if ok, why := EligibleFor("v1.65.1+custom.abc", "", ""); ok || why == "" {
		t.Errorf("source build without build_command must not be eligible: %v %q", ok, why)
	}
	if ok, why := EligibleFor("v1.65.1+custom.abc", "", "make build"); !ok {
		t.Errorf("source build with build_command must be eligible: %q", why)
	}
	if ok, why := EligibleFor("v1.65.1+custom.abc", Channel, ""); !ok {
		t.Errorf("release build with +build metadata must be eligible: %q", why)
	}
	if ok, why := EligibleFor("v1.65.1-4-gabc", "", "make build"); ok || why == "" {
		t.Errorf("git-describe dev build with build_command must not be eligible: %v %q", ok, why)
	}
}
