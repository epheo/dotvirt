package config

import (
	"strings"
	"testing"
)

// An origin the API's cross-origin check would reject fails at startup, not as
// a 403 on every UI write.
func TestLoadRejectsInvalidUIOrigin(t *testing.T) {
	for _, o := range []string{"http://localhost:5173/", "http://localhost:5173/app", "*"} {
		if _, err := Load([]string{"-ui-origin", o, "-session-secret", "s"}); err == nil {
			t.Errorf("ui-origin %q accepted", o)
		}
	}
	for _, o := range []string{"", "http://localhost:5173"} {
		if _, err := Load([]string{"-ui-origin", o, "-session-secret", "s"}); err != nil {
			t.Errorf("ui-origin %q rejected: %v", o, err)
		}
	}
}

// A project label the snapshot could not select by fails at startup, naming
// the flag, instead of reading as a cluster with no projects.
func TestLoadRejectsInvalidProjectLabel(t *testing.T) {
	for _, l := range []string{"", "dotvirt.io/project=x", "bad key", "a/b/c"} {
		_, err := Load([]string{"-project-label", l, "-session-secret", "s"})
		if err == nil || !strings.Contains(err.Error(), "-project-label") {
			t.Errorf("project-label %q: err %v, want one naming the flag", l, err)
		}
	}
	if _, err := Load([]string{"-project-label", "dotvirt.io/project", "-session-secret", "s"}); err != nil {
		t.Errorf("the default label rejected: %v", err)
	}
}

// Every forge link the UI renders starts with the web base, so only an
// absolute http(s) URL is taken.
func TestLoadChecksTheForgeWebURL(t *testing.T) {
	for _, u := range []string{
		"javascript:alert(1)", "/forge", "c.example/forge", "ftp://c.example", "https:///forge",
		"https://?x", "https://@", "https://host:abc", "https://u:p@host", "https://host?x", "https://host?", "https://host#f", "https://host/a b",
		"https://host/%zz", "https://host/a%2", "https://host/a\x7fb", "https://host/a\x01b",
	} {
		_, err := Load([]string{"-forge-web-url", u, "-session-secret", "s"})
		if err == nil || !strings.Contains(err.Error(), "-forge-web-url") {
			t.Errorf("forge-web-url %q: err %v, want one naming the flag", u, err)
		}
	}
	c, err := Load([]string{"-forge-web-url", "https://c.example/forge", "-session-secret", "s"})
	if err != nil || c.ForgeWebURL != "https://c.example/forge" {
		t.Errorf("a https base: %+v, %v", c, err)
	}
}

// A provider's branding is checked at startup: a product name the masthead
// carries as text, and few https masthead links.
func TestLoadChecksTheBranding(t *testing.T) {
	for _, args := range [][]string{
		{"-product-name", "Uni\nwatt"},
		{"-product-name", strings.Repeat("a", 41)},
		{"-masthead-links", `[{"label":"a","url":"http://c.example"}]`},
		{"-masthead-links", `not json`},
	} {
		if _, err := Load(append(args, "-session-secret", "s")); err == nil || !strings.Contains(err.Error(), args[0]) {
			t.Errorf("%v: err %v, want one naming the flag", args, err)
		}
	}
	c, err := Load([]string{"-product-name", "Uniwatt Cloud", "-masthead-links", `[{"label":"Account","url":"https://c.example/account"}]`, "-branding-dir", "/etc/dotvirt/branding", "-session-secret", "s"})
	if err != nil || c.ProductName != "Uniwatt Cloud" || len(c.MastheadLinks) != 1 || c.BrandingDir != "/etc/dotvirt/branding" {
		t.Errorf("a provider's branding: %+v, %v", c, err)
	}
}

// What tenant repos may declare beyond the listed kinds comes from the
// operator. A value it cannot read, or one naming a kind no tenant repo may
// apply, fails at startup rather than disagree with the AppProjects.
func TestLoadReadsTheTenantKinds(t *testing.T) {
	c, err := Load([]string{"-session-secret", "s"})
	if err != nil || c.TenantKinds.Allowed != nil {
		t.Fatalf("default: %+v, %v", c.TenantKinds, err)
	}
	c, err = Load([]string{"-session-secret", "s", "-tenant-kinds-allowed", "apps/Deployment,/Service"})
	if err != nil || !c.TenantKinds.Allows("apps", "Deployment") || !c.TenantKinds.Allows("", "Service") ||
		c.TenantKinds.Allows("apps", "StatefulSet") {
		t.Errorf("allowed: %+v, %v", c.TenantKinds, err)
	}
	// The operator adds the impersonated kinds while Argo syncs as the
	// projects' own accounts.
	c, err = Load([]string{"-session-secret", "s", "-tenant-kinds-allowed", "vdi.desku.be/VdiPool,vdi.desku.be/VdiInstance"})
	if err != nil || !c.TenantKinds.Allows("vdi.desku.be", "VdiPool") || !c.TenantKinds.Allows("vdi.desku.be", "VdiInstance") || c.TenantKinds.Extra() {
		t.Errorf("impersonated: %+v, %v", c.TenantKinds, err)
	}
	for _, bad := range []string{"Deployment", "apps/*", "rbac.authorization.k8s.io/Role", "vdi.desku.be/VdiClaim", "vdi.desku.be/VdiPairing"} {
		if _, err := Load([]string{"-session-secret", "s", "-tenant-kinds-allowed", bad}); err == nil || !strings.Contains(err.Error(), "-tenant-kinds-allowed") {
			t.Errorf("%q: err %v, want one naming the flag", bad, err)
		}
	}
}
