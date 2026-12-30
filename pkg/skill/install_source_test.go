package skill

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGlobalSkillWinsOverWorkspaceShadow(t *testing.T) {
	home := t.TempDir()
	globalDir := filepath.Join(home, "skills", "review-playbook")
	workspaceDir := filepath.Join(home, "workspace", "skills", "review-playbook")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalDir, "SKILL.md"), []byte("---\nname: review-playbook\ndescription: global\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "SKILL.md"), []byte("---\nname: review-playbook\ndescription: workspace\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &Registry{}
	if err := reg.Refresh(home); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	entry, ok := reg.Lookup("review-playbook")
	if !ok {
		t.Fatal("expected to find global skill")
	}
	if entry.SkillDir == workspaceDir {
		t.Fatalf("workspace shadow unexpectedly won: %+v", entry)
	}
}

func TestInstallOverrideNameContainment(t *testing.T) {
	cases := []struct {
		name     string
		installs bool
	}{
		{name: "../sentinel"},
		{name: "a/b"},
		{name: "."},
		{name: ".."},
		{name: "demo", installs: true},
		{name: " demo ", installs: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "demo")
			writeDiscoverySkill(t, source, "name: demo\ndescription: Demo skill", "body")

			dest := t.TempDir()
			parent := filepath.Dir(dest)
			destMarker := filepath.Join(dest, "dest-marker.txt")
			if err := os.WriteFile(destMarker, []byte("dest"), 0o644); err != nil {
				t.Fatal(err)
			}
			parentMarker := filepath.Join(parent, "parent-marker.txt")
			if err := os.WriteFile(parentMarker, []byte("parent"), 0o644); err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(parent, "sentinel")
			if err := os.MkdirAll(sentinel, 0o755); err != nil {
				t.Fatal(err)
			}
			sentinelMarker := filepath.Join(sentinel, "marker.txt")
			if err := os.WriteFile(sentinelMarker, []byte("sentinel"), 0o644); err != nil {
				t.Fatal(err)
			}

			err := installSkillDirWithLock("", source, dest, tc.name, LockEntry{})
			if tc.installs {
				if err != nil {
					t.Fatalf("legitimate install name %q was refused: %v", tc.name, err)
				}
				if _, statErr := os.Stat(filepath.Join(dest, "demo", "SKILL.md")); statErr != nil {
					t.Fatalf("installed skill missing: %v", statErr)
				}
				if tc.name != "demo" {
					if _, statErr := os.Stat(filepath.Join(dest, tc.name)); !os.IsNotExist(statErr) {
						t.Fatalf("untrimmed install directory created for %q: stat err=%v", tc.name, statErr)
					}
				}
				return
			}

			if err == nil {
				t.Errorf("install name %q was accepted, want refusal", tc.name)
			}
			for _, marker := range []string{sentinelMarker, destMarker, parentMarker} {
				if _, statErr := os.Stat(marker); statErr != nil {
					t.Fatalf("marker %s did not survive refused install of %q: %v", marker, tc.name, statErr)
				}
			}
		})
	}
}
