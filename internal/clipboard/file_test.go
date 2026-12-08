package clipboard

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSanitizeFileNameAndRelPathSecurity(t *testing.T) {
	if got := sanitizeFileName(`..\..\evil:name?.pdf`); got != "evil_name_.pdf" {
		t.Fatalf("unexpected sanitized name: %q", got)
	}
	if got := sanitizeFileName("   "); got != "file" {
		t.Fatalf("expected fallback 'file', got %q", got)
	}
	if got := sanitizeFileName("CON.txt"); got != "_CON.txt" {
		t.Fatalf("expected reserved Windows device name neutralized, got %q", got)
	}
	if got := sanitizeFileName("nul"); got != "_nul" {
		t.Fatalf("expected reserved Windows device name neutralized, got %q", got)
	}
	for _, tc := range []struct{ in, want string }{
		{"CON.tar.gz", "_CON.tar.gz"},
		{"NUL .txt", "_NUL .txt"},
		{"aux.a.b", "_aux.a.b"},
		{"LPT1   .pdf", "_LPT1   .pdf"},
		{"console.txt", "console.txt"},
	} {
		if got := sanitizeFileName(tc.in); got != tc.want {
			t.Fatalf("sanitizeFileName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Bad relative paths must be rejected
	for _, bad := range []string{
		"",
		"/",
		"/etc/passwd",
		"../secret.txt",
		"a/../../secret.txt",
		"a/./b",
		"a//b",
		`a\b.txt`,
		`C:/Windows/System32`,
		"C:foo.txt",
		"bad\x00name.txt",
		"bad\nname.txt",
	} {
		if got, err := sanitizeRelPath(bad); err == nil {
			t.Fatalf("sanitizeRelPath(%q) unexpectedly accepted -> %q", bad, got)
		}
	}

	if got, err := sanitizeRelPath("docs/2026/报告 (1).pdf"); err != nil || got != "docs/2026/报告 (1).pdf" {
		t.Fatalf("sanitizeRelPath valid path failed: %q err=%v", got, err)
	}
}

func TestValidateLocalFilesSingleZeroMultiAndDirectory(t *testing.T) {
	root := t.TempDir()

	// 1. 0-byte file MUST be allowed
	zeroPath := filepath.Join(root, ".gitkeep")
	if err := os.WriteFile(zeroPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mZero, err := ValidateLocalFiles([]string{zeroPath})
	if err != nil {
		t.Fatalf("expected 0-byte file to be accepted, got %v", err)
	}
	if mZero.TotalSize != 0 || mZero.FileCount != 1 || mZero.DisplayName != ".gitkeep" {
		t.Fatalf("unexpected 0-byte manifest: %+v", mZero)
	}

	// 2. Multiple files with colliding basenames from different folders
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	if err := os.MkdirAll(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o700); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(dirA, "note.txt")
	f2 := filepath.Join(dirB, "note.txt")
	f3 := filepath.Join(dirB, "photo.png")
	_ = os.WriteFile(f1, []byte("first"), 0o600)
	_ = os.WriteFile(f2, []byte("second"), 0o600)
	_ = os.WriteFile(f3, []byte("pngdata"), 0o600)

	mMulti, err := ValidateLocalFiles([]string{f1, f2, f3})
	if err != nil {
		t.Fatalf("multi-file validate failed: %v", err)
	}
	if len(mMulti.Roots) != 3 || mMulti.Roots[0] != "note.txt" || mMulti.Roots[1] != "note (1).txt" || mMulti.Roots[2] != "photo.png" {
		t.Fatalf("unexpected disambiguated roots: %+v", mMulti.Roots)
	}
	if mMulti.DisplayName != "note.txt + 2 items" || mMulti.TotalSize != int64(len("first")+len("second")+len("pngdata")) {
		t.Fatalf("unexpected multi manifest: %+v", mMulti)
	}

	// 3. Nested directory tree (including empty subdir and 0-byte file)
	proj := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(proj, "sub", "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(proj, "README.md"), []byte("# Hi"), 0o600)
	_ = os.WriteFile(filepath.Join(proj, "sub", "empty.txt"), nil, 0o600)

	mDir, err := ValidateLocalFiles([]string{proj})
	if err != nil {
		t.Fatalf("directory validate failed: %v", err)
	}
	if len(mDir.Roots) != 1 || mDir.Roots[0] != "project" || mDir.FileCount != 5 || mDir.TotalSize != 4 {
		t.Fatalf("unexpected directory manifest: %+v", mDir)
	}

	// 4. Symlinks MUST be rejected (top-level and inside directory)
	if runtime.GOOS != "windows" {
		linkTop := filepath.Join(root, "link.txt")
		if err := os.Symlink(f1, linkTop); err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateLocalFiles([]string{linkTop}); err == nil {
			t.Fatal("expected top-level symlink to be rejected")
		}
		symDir := filepath.Join(root, "with-link")
		_ = os.MkdirAll(symDir, 0o700)
		_ = os.Symlink(f1, filepath.Join(symDir, "inner-link"))
		if _, err := ValidateLocalFiles([]string{symDir}); err == nil {
			t.Fatal("expected directory containing symlink to be rejected")
		}
	}

	// 5. MaxFileCount cap enforced
	manyDir := filepath.Join(root, "too-many")
	_ = os.MkdirAll(manyDir, 0o700)
	for i := 0; i < MaxFileCount+2; i++ {
		_ = os.WriteFile(filepath.Join(manyDir, fmt.Sprintf("f-%03d.txt", i)), []byte("x"), 0o600)
	}
	if _, err := ValidateLocalFiles([]string{manyDir}); err == nil {
		t.Fatalf("expected > MaxFileCount (%d) to be rejected", MaxFileCount)
	}
}

func TestValidateRemoteManifestSecurity(t *testing.T) {
	// Valid remote manifest
	m, err := validateRemoteManifest(
		[]string{"docs", "a.txt"},
		[]FileEntry{
			{RelPath: "docs", IsDir: true},
			{RelPath: "docs/sub.txt", Size: 10},
			{RelPath: "a.txt", Size: 0},
		},
		10,
		MaxFileBytes,
	)
	if err != nil || m.FileCount != 3 || m.DisplayName != "docs + 1 items" {
		t.Fatalf("valid remote manifest rejected: %+v err=%v", m, err)
	}

	// Traversal entry rejected
	if _, err := validateRemoteManifest([]string{"docs"}, []FileEntry{{RelPath: "docs/../evil", Size: 1}}, 1, MaxFileBytes); err == nil {
		t.Fatal("expected traversal entry rejected")
	}
	// Entry outside declared roots rejected
	if _, err := validateRemoteManifest([]string{"docs"}, []FileEntry{{RelPath: "docs", IsDir: true}, {RelPath: "other.txt", Size: 1}}, 1, MaxFileBytes); err == nil {
		t.Fatal("expected undeclared root entry rejected")
	}
	// TotalSize mismatch rejected
	if _, err := validateRemoteManifest([]string{"a.txt"}, []FileEntry{{RelPath: "a.txt", Size: 5}}, 10, MaxFileBytes); err == nil {
		t.Fatal("expected totalSize mismatch rejected")
	}
	// Case-insensitive duplicate rejected
	if _, err := validateRemoteManifest([]string{"a.txt", "A.TXT"}, []FileEntry{{RelPath: "a.txt", Size: 1}, {RelPath: "A.TXT", Size: 1}}, 2, MaxFileBytes); err == nil {
		t.Fatal("expected duplicate root rejected")
	}
}
