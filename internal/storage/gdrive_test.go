package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

type mockDriveFile struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	MimeType string   `json:"mimeType"`
	Parents  []string `json:"parents"`
	Trashed  bool     `json:"trashed"`
	Size     int64    `json:"size,string,omitempty"`
}

func TestGDriveNoFolderCreationOnReadOrDelete(t *testing.T) {
	var mu sync.Mutex
	files := make(map[string]*mockDriveFile)
	idCounter := int32(100)

	// Pre-create root folder
	files["root-id"] = &mockDriveFile{
		ID:       "root-id",
		Name:     "CastorLodge",
		MimeType: "application/vnd.google-apps.folder",
		Parents:  []string{"root"},
	}

	var folderCreateCount int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		w.Header().Set("Content-Type", "application/json")

		// Handle DELETE /files/{id}
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/files/") {
			id := strings.TrimPrefix(r.URL.Path, "/files/")
			delete(files, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Handle GET /files/{id}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/files/") {
			id := strings.TrimPrefix(r.URL.Path, "/files/")
			if f, ok := files[id]; ok {
				_ = json.NewEncoder(w).Encode(f)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error": {"code": 404, "message": "File not found"}}`))
			return
		}

		// Handle POST /files (creation)
		if r.Method == http.MethodPost && (r.URL.Path == "/files" || strings.HasPrefix(r.URL.Path, "/upload/drive/v3/files")) {
			var mf mockDriveFile
			bodyBytes, _ := io.ReadAll(r.Body)
			if strings.Contains(r.Header.Get("Content-Type"), "multipart") {
				start := bytes.Index(bodyBytes, []byte("{"))
				end := bytes.LastIndex(bodyBytes, []byte("}"))
				if start >= 0 && end > start {
					_ = json.Unmarshal(bodyBytes[start:end+1], &mf)
				}
			} else {
				_ = json.Unmarshal(bodyBytes, &mf)
			}
			newID := fmt.Sprintf("id-%d", atomic.AddInt32(&idCounter, 1))
			mf.ID = newID
			files[newID] = &mf

			if mf.MimeType == "application/vnd.google-apps.folder" {
				atomic.AddInt32(&folderCreateCount, 1)
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(mf)
			return
		}

		// Handle GET /files (list)
		if r.Method == http.MethodGet && r.URL.Path == "/files" {
			q := r.URL.Query().Get("q")
			var matched []mockDriveFile

			for _, f := range files {
				if f.Trashed {
					continue
				}
				match := true
				// Simple mock query evaluator
				if strings.Contains(q, "in parents") {
					for _, part := range strings.Split(q, "and") {
						part = strings.TrimSpace(part)
						if strings.Contains(part, "in parents") {
							parentID := strings.Trim(strings.Split(part, "in parents")[0], "' ")
							hasParent := false
							for _, p := range f.Parents {
								if p == parentID {
									hasParent = true
									break
								}
							}
							if !hasParent {
								match = false
							}
						}
						if strings.Contains(part, "name =") {
							name := strings.Trim(strings.Split(part, "name =")[1], "' ")
							if f.Name != name {
								match = false
							}
						}
						if strings.Contains(part, "mimeType = 'application/vnd.google-apps.folder'") {
							if f.MimeType != "application/vnd.google-apps.folder" {
								match = false
							}
						}
						if strings.Contains(part, "mimeType != 'application/vnd.google-apps.folder'") {
							if f.MimeType == "application/vnd.google-apps.folder" {
								match = false
							}
						}
					}
				}
				if match {
					matched = append(matched, *f)
				}
			}

			resp := map[string]interface{}{
				"files": matched,
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	ctx := context.Background()
	prov, err := NewGDriveProvider(ctx, "test-gdrive", "CastorLodge",
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("failed to init GDriveProvider: %v", err)
	}
	defer prov.Close()

	// Initial folder creation count (should be 0 because CastorLodge was pre-created)
	initialCount := atomic.LoadInt32(&folderCreateCount)

	// Test 1: Delete non-existent file in a non-existent subfolder ("ostamand/consoshop/common.tar.zst.age")
	// MUST NOT create "ostamand" or "consoshop" folder!
	err = prov.Delete(ctx, "ostamand/consoshop/common.tar.zst.age")
	if err != nil {
		t.Errorf("expected Delete to succeed (noop), got: %v", err)
	}
	if atomic.LoadInt32(&folderCreateCount) != initialCount {
		t.Errorf("Delete created folder(s)! Expected %d, got %d", initialCount, atomic.LoadInt32(&folderCreateCount))
	}

	// Test 2: NewReader on non-existent file in a non-existent subfolder
	// MUST NOT create "ostamand" or "consoshop" folder!
	_, err = prov.NewReader(ctx, "ostamand/consoshop/common.tar.zst.age")
	if err == nil {
		t.Errorf("expected NewReader to fail for non-existent file")
	}
	if atomic.LoadInt32(&folderCreateCount) != initialCount {
		t.Errorf("NewReader created folder(s)! Expected %d, got %d", initialCount, atomic.LoadInt32(&folderCreateCount))
	}

	// Test 3: Move from non-existent source
	// MUST NOT create "ostamand" or "consoshop" folder!
	err = prov.Move(ctx, "ostamand/consoshop/common.tar.zst.age", "ostamand/vault/hash.tar.zst.age")
	if err == nil {
		t.Errorf("expected Move to fail for non-existent source file")
	}
	if atomic.LoadInt32(&folderCreateCount) != initialCount {
		t.Errorf("Move created source folder(s)! Expected %d, got %d", initialCount, atomic.LoadInt32(&folderCreateCount))
	}

	// Test 4: NewWriter DOES create target folder hierarchy when writing
	w, err := prov.NewWriter(ctx, "ostamand/vault/hash.tar.zst.age")
	if err != nil {
		t.Fatalf("failed to open NewWriter: %v", err)
	}
	_, _ = w.Write([]byte("encrypted archive data"))
	_ = w.Close()

	// ostamand and vault folders must have been created (2 folders)
	if atomic.LoadInt32(&folderCreateCount) != initialCount+2 {
		t.Errorf("NewWriter expected 2 folders created (ostamand, vault), got: %d", atomic.LoadInt32(&folderCreateCount)-initialCount)
	}

	// Test 5: Deleting the only file in ostamand/vault should prune vault folder
	err = prov.Delete(ctx, "ostamand/vault/hash.tar.zst.age")
	if err != nil {
		t.Fatalf("failed to delete file: %v", err)
	}

	// Verify vault folder was pruned from mock files
	mu.Lock()
	vaultExists := false
	for _, f := range files {
		if f.Name == "vault" && f.MimeType == "application/vnd.google-apps.folder" {
			vaultExists = true
			break
		}
	}
	mu.Unlock()

	if vaultExists {
		t.Errorf("expected empty vault folder to be pruned after deleting its only file")
	}
}

func TestGDrivePruneOldRevisions(t *testing.T) {
	var mu sync.Mutex
	deletedRevs := make(map[string]bool)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/revisions") {
			if r.URL.Query().Get("pageToken") == "" {
				_, _ = w.Write([]byte(`{
					"nextPageToken": "page2",
					"revisions": [
						{"id": "rev-1", "keepForever": false},
						{"id": "rev-pinned", "keepForever": true}
					]
				}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"revisions": [
					{"id": "rev-2", "keepForever": false},
					{"id": "rev-head", "keepForever": false}
				]
			}`))
			return
		}
		if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/revisions/") {
			parts := strings.Split(r.URL.Path, "/")
			revID := parts[len(parts)-1]
			mu.Lock()
			deletedRevs[revID] = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	ctx := context.Background()
	srv, err := drive.NewService(ctx, option.WithEndpoint(ts.URL), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}
	prov := &GDriveProvider{
		name:    "test-gdrive",
		service: srv,
	}

	prov.pruneOldRevisions(ctx, "file-123", "rev-head")

	mu.Lock()
	defer mu.Unlock()
	if !deletedRevs["rev-1"] || !deletedRevs["rev-2"] {
		t.Errorf("expected rev-1 and rev-2 to be pruned, got deleted=%v", deletedRevs)
	}
	if deletedRevs["rev-head"] {
		t.Errorf("head revision rev-head must NOT be deleted")
	}
	if deletedRevs["rev-pinned"] {
		t.Errorf("keepForever revision rev-pinned must NOT be deleted")
	}
}
