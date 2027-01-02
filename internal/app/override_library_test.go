package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"gopurr/internal/patch"
	"gopurr/internal/profile"
)

func TestOverrideLibraryValidatesInactiveSubscriptionsAndRollsBack(t *testing.T) {
	a := extensionTestApp(t)
	var err error
	a.store, err = profile.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "inactive.yaml")
	if err := os.WriteFile(file, []byte("rules: [MATCH,DIRECT]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := a.store.AddFile(file, "Inactive")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetActive(""); err != nil {
		t.Fatal(err)
	}
	next := a.ov
	next.Library = []patch.OverrideTemplate{{ID: "work", Name: "Work", YAML: "tcp-concurrent: true"}}
	if _, err := a.commitOverrideLibrary(next); err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetOverrides(p.ID, patch.ProfileOverrides{TemplateIDs: []string{"work"}}); err != nil {
		t.Fatal(err)
	}
	before := readExtensionFile(t, a.ovPath)
	next = a.ov
	next.Library = slices.Clone(a.ov.Library)
	next.Library[0].YAML = "rules:\n  - MATCH,MissingGroup"
	if _, err := a.commitOverrideLibrary(next); err == nil {
		t.Fatal("inactive subscription broken by edit")
	}
	if string(before) != string(readExtensionFile(t, a.ovPath)) || a.ov.Library[0].YAML != "tcp-concurrent: true" {
		t.Fatal("invalid edit changed saved library")
	}
	// Deleting a template is rejected even if only an inactive profile uses it.
	next = a.ov
	next.Library = nil
	if _, err := a.commitOverrideLibrary(next); err == nil {
		t.Fatal("inactive reference lost")
	}
	// A failed atomic write keeps definitions and application order unchanged.
	next = a.ov
	next.Library = slices.Clone(a.ov.Library)
	next.Library[0].Name = "Candidate"
	a.ovPath = t.TempDir()
	if _, err := a.commitOverrideLibrary(next); err == nil || a.ov.Library[0].Name != "Work" {
		t.Fatal("failed write published candidate")
	}
}

func TestOverrideLibraryRepairRollsBackLastAcceptedRuntime(t *testing.T) {
	for _, outcome := range []string{"accepted", "write failed", "kernel rejected"} {
		t.Run(outcome, func(t *testing.T) {
			a, reloads := newSettingsTestApp(t, func(raw string) bool {
				return outcome == "kernel rejected" && strings.Contains(raw, "tcp-concurrent: true")
			})
			accepted, err := os.ReadFile(a.mgr.ConfigPath())
			if err != nil {
				t.Fatal(err)
			}
			// Model a saved template becoming incompatible after the source is
			// changed externally. The kernel still has its earlier valid config.
			a.ov.Library = []patch.OverrideTemplate{{ID: "work", Name: "Work", YAML: "rules:\n  - MATCH,MissingGroup\n"}}
			a.ov.TemplateIDs = []string{"work"}
			if err := a.saveOverridesAtomic(); err != nil {
				t.Fatal(err)
			}
			next := a.ov
			next.Library = slices.Clone(a.ov.Library)
			next.Library[0].YAML = "tcp-concurrent: true"
			if outcome == "write failed" {
				a.ovPath = t.TempDir()
			}
			_, err = a.commitOverrideLibrary(next)
			if outcome == "accepted" {
				if err != nil || a.ov.Library[0].YAML != "tcp-concurrent: true" {
					t.Fatalf("valid repair rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("failure was accepted")
			}
			if a.ov.Library[0].YAML != "rules:\n  - MATCH,MissingGroup\n" {
				t.Fatal("failed repair published preferences")
			}
			requests := reloads()
			if len(requests) != 2 || requests[1] != string(accepted) {
				t.Fatalf("did not restore actual accepted runtime: %d requests, %v", len(requests), err)
			}
		})
	}
}
