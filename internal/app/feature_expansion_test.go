package app

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"gopurr/internal/patch"
	"gopurr/internal/profile"
)

func addFeatureProfile(t *testing.T, a *App, name string) profile.Profile {
	t.Helper()
	file := filepath.Join(a.dir, name+".yaml")
	if err := os.WriteFile(file, []byte("rules: [\"MATCH,DIRECT\"]"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := a.store.AddFile(file, name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProfileOverridesSwitchBackupAndSourceRefresh(t *testing.T) {
	a, _ := newSettingsTestApp(t, nil)
	first := addFeatureProfile(t, a, "work")
	second := addFeatureProfile(t, a, "personal")
	dns := patch.DefaultDNSSettings()
	dns.Nameserver = []string{"119.29.29.29"}
	if _, err := a.commitProfileOverrides(first.ID, patch.ProfileOverrides{ExtraRules: []string{"DOMAIN,work.example,DIRECT"}, DNS: &dns}); err != nil {
		t.Fatal(err)
	}
	if err := a.refreshManagedProfile(first.ID); err != nil {
		t.Fatal(err)
	}
	raw, err := a.configBytes()
	if err != nil || !strings.Contains(string(raw), "work.example") || !strings.Contains(string(raw), "119.29.29.29") {
		t.Fatalf("active overrides missing: %s %v", raw, err)
	}
	if err := a.store.SetActive(second.ID); err != nil {
		t.Fatal(err)
	}
	raw, err = a.configBytes()
	if err != nil || strings.Contains(string(raw), "work.example") {
		t.Fatal("overrides leaked across profiles")
	}
	snapshot, err := a.backupSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetOverrides(first.ID, patch.ProfileOverrides{}); err != nil {
		t.Fatal(err)
	}
	if err := a.restoreBackup(snapshot); err != nil {
		t.Fatal(err)
	}
	saved, err := a.store.Get(first.ID)
	if err != nil || saved.Overrides == nil || len(saved.Overrides.ExtraRules) != 1 {
		t.Fatal("backup lost per-profile overrides")
	}
}

func TestProfileOverridesRollbackRejectedKernelAndFailedSave(t *testing.T) {
	a, reloads := newSettingsTestApp(t, func(raw string) bool { return strings.Contains(raw, "rejected.example") })
	p := addFeatureProfile(t, a, "work")
	if _, err := a.commitProfileOverrides(p.ID, patch.ProfileOverrides{ExtraRules: []string{"DOMAIN,rejected.example,DIRECT"}}); err == nil {
		t.Fatal("kernel rejection accepted")
	}
	saved, _ := a.store.Get(p.ID)
	if saved.Overrides != nil {
		t.Fatal("rejected override persisted")
	}
	requests := reloads()
	if len(requests) != 2 || !strings.Contains(requests[0], "rejected.example") || strings.Contains(requests[1], "rejected.example") {
		t.Fatal("old runtime not restored after rejection")
	}
	index := filepath.Join(a.dir, "profiles.json")
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(index, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.commitProfileOverrides(p.ID, patch.ProfileOverrides{ExtraRules: []string{"DOMAIN,unsaved.example,DIRECT"}}); err == nil {
		t.Fatal("save failure accepted")
	}
	saved, _ = a.store.Get(p.ID)
	requests = reloads()
	if saved.Overrides != nil || len(requests) != 4 || strings.Contains(requests[3], "unsaved.example") {
		t.Fatal("failed persistence changed runtime or metadata")
	}
}

func TestOverviewDNSChangesOnlyActiveSubscriptionAndKeepsServers(t *testing.T) {
	a, _ := newSettingsTestApp(t, nil)
	p := addFeatureProfile(t, a, "work")
	global, local := patch.DefaultDNSSettings(), patch.DefaultDNSSettings()
	global.Nameserver, local.Nameserver = []string{"1.1.1.1"}, []string{"119.29.29.29"}
	a.ov.DNS = &global
	if _, err := a.commitProfileOverrides(p.ID, patch.ProfileOverrides{DNS: &local}); err != nil {
		t.Fatal(err)
	}
	nativeDispatchFixture(t)
	nativeInvoke(t, a, "desktop.features.policy", map[string]any{"id": p.ID, "kind": "dns", "enabled": false})
	saved := a.profileOverrides(p.ID)
	if saved.DNS == nil || saved.DNSEnable == nil || *saved.DNSEnable || saved.DNS.Nameserver[0] != "119.29.29.29" || !a.ov.DNS.Enable {
		t.Fatal("overview toggle changed global DNS or discarded profile servers")
	}
}

func TestProfileOverridesRetainIsolatedMeshRoutes(t *testing.T) {
	a, reloads := newSettingsTestApp(t, nil)
	p := addFeatureProfile(t, a, "mesh-work")
	f := fixtureMesh(a)
	f.snap.Status.ProxyAddress, f.snap.Status.ProxyPassword = "127.0.0.1:42123", strings.Repeat("a", 64)
	for _, running := range []bool{true, false} {
		f.snap.Status.Running = running
		f.snap.Status.RouteIPs = []netip.Addr{netip.MustParseAddr("100.70.0.2")}
		if _, err := a.commitProfileOverrides(p.ID, patch.ProfileOverrides{ExtraRules: []string{"DOMAIN,work.example,DIRECT"}}); err != nil {
			t.Fatal(err)
		}
		applied := reloads()[len(reloads())-1]
		if !strings.Contains(applied, "__GOPURR_TAILNET__") || !strings.Contains(applied, "100.70.0.2/32") || !strings.Contains(applied, "work.example") {
			t.Fatal("profile apply removed isolated mesh routes")
		}
	}
	snapshot, err := a.backupSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range snapshot.Files {
		if strings.Contains(string(data), strings.Repeat("a", 64)) {
			t.Fatal("runtime mesh credentials leaked into backup")
		}
	}
}
