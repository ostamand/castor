package storage

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPathTraversalInLocalProvider(t *testing.T) {
	dir := t.TempDir()
	p, err := NewLocalProvider("test", dir)
	if err != nil {
		t.Fatal(err)
	}

	// Attempt path traversal
	malicious := []string{
		"../../etc/passwd",
		"../escape",
		"valid/../../../escape",
		"archives/../../escape",
	}

	for _, name := range malicious {
		resolved := p.resolvePath(name)
		if !strings.HasPrefix(resolved, dir) {
			t.Errorf("path traversal not blocked for %q: resolved to %q (outside %q)", name, resolved, dir)
		}
	}

	// Verify normal paths still work
	normal := p.resolvePath("ns/target.tar.zst.age")
	expected := filepath.Join(dir, "ns", "target.tar.zst.age")
	if normal != expected {
		t.Errorf("normal path resolution broken: got %q, want %q", normal, expected)
	}
}

func TestPathTraversalInGCSProvider(t *testing.T) {
	p := &GCSProvider{
		name:   "test-gcs",
		prefix: "archives/workstation",
	}

	malicious := []string{
		"../../etc/passwd",
		"../escape",
		"valid/../../../escape",
	}

	for _, name := range malicious {
		resolved := p.fullPath(name)
		if !strings.HasPrefix(resolved, "archives/workstation/") {
			t.Errorf("GCS path traversal not blocked for %q: resolved to %q", name, resolved)
		}
	}

	normal := p.fullPath("my-app.tar.zst.age")
	if normal != "archives/workstation/my-app.tar.zst.age" {
		t.Errorf("normal path resolution broken: got %q", normal)
	}
}

func TestPathTraversalInDropboxProvider(t *testing.T) {
	p := &DropboxProvider{
		name:       "test-dropbox",
		folderPath: "CastorLodge/workstation",
	}

	malicious := []string{
		"../../etc/passwd",
		"../escape",
		"valid/../../../escape",
	}

	for _, name := range malicious {
		resolved := p.resolvePath(name)
		if !strings.HasPrefix(resolved, "/CastorLodge/workstation/") {
			t.Errorf("Dropbox path traversal not blocked for %q: resolved to %q", name, resolved)
		}
	}

	normal := p.resolvePath("my-app.tar.zst.age")
	if normal != "/CastorLodge/workstation/my-app.tar.zst.age" {
		t.Errorf("normal path resolution broken: got %q", normal)
	}
}
