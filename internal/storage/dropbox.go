package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	defaultDropboxAPIURL     = "https://api.dropboxapi.com/2"
	defaultDropboxContentURL = "https://content.dropboxapi.com/2"
	defaultDropboxChunkSize  = 8 * 1024 * 1024 // 8 MB chunks for streaming upload sessions
)

// DropboxProvider implements storage.Provider for Dropbox v2 REST API
type DropboxProvider struct {
	name       string
	folderPath string
	client     *http.Client
	apiURL     string
	contentURL string
	chunkSize  int
}

// NewDropboxProvider creates a new Dropbox storage provider
func NewDropboxProvider(name, folderPath string, client *http.Client) *DropboxProvider {
	return &DropboxProvider{
		name:       name,
		folderPath: strings.Trim(folderPath, "/"),
		client:     client,
		apiURL:     defaultDropboxAPIURL,
		contentURL: defaultDropboxContentURL,
		chunkSize:  defaultDropboxChunkSize,
	}
}

func (d *DropboxProvider) Name() string { return d.name }
func (d *DropboxProvider) Type() string { return "dropbox" }
func (d *DropboxProvider) Close() error { return nil }

// resolvePath normalizes objectName into a valid Dropbox absolute path starting with /
func (d *DropboxProvider) resolvePath(objectName string) string {
	cleanName := strings.Trim(objectName, "/")
	// Sanitize to prevent path traversal
	sanitized := path.Clean("/" + cleanName)
	sanitized = strings.TrimPrefix(sanitized, "/")
	if d.folderPath == "" {
		return "/" + sanitized
	}
	return "/" + path.Join(d.folderPath, sanitized)
}

// listFolderPath returns the path string used for list_folder (empty string for root)
func (d *DropboxProvider) listFolderPath(prefix string) string {
	cleanPrefix := strings.Trim(prefix, "/")
	var combined string
	if d.folderPath == "" {
		combined = cleanPrefix
	} else if cleanPrefix == "" {
		combined = d.folderPath
	} else {
		combined = path.Join(d.folderPath, cleanPrefix)
	}

	if combined == "" || combined == "." {
		return ""
	}
	return "/" + combined
}

type dropboxWriter struct {
	ctx        context.Context
	provider   *DropboxProvider
	targetPath string
	buf        *bytes.Buffer
	sessionID  string
	offset     int64
	chunkSize  int
	closed     bool
}

func (w *dropboxWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, fmt.Errorf("write on closed Dropbox writer")
	}

	total := len(p)
	w.buf.Write(p)

	for w.buf.Len() >= w.chunkSize {
		chunk := w.buf.Next(w.chunkSize)
		if err := w.flushChunk(chunk); err != nil {
			return 0, err
		}
	}

	return total, nil
}

func (w *dropboxWriter) flushChunk(chunk []byte) error {
	if w.sessionID == "" {
		// Start a new upload session
		type startArgs struct {
			Close bool `json:"close"`
		}
		argsJSON, _ := json.Marshal(startArgs{Close: false})

		resp, err := w.provider.doWithRetry(w.ctx, true, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(
				w.ctx,
				http.MethodPost,
				w.provider.contentURL+"/files/upload_session/start",
				bytes.NewReader(chunk),
			)
			if err != nil {
				return nil, fmt.Errorf("failed to create upload_session/start request: %w", err)
			}
			req.Header.Set("Content-Type", "application/octet-stream")
			req.Header.Set("Dropbox-API-Arg", string(argsJSON))
			return req, nil
		})
		if err != nil {
			return fmt.Errorf("upload_session/start failed: %w", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			return fmt.Errorf("upload_session/start returned HTTP %d: %s", resp.StatusCode, string(body))
		}

		var res struct {
			SessionID string `json:"session_id"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			return fmt.Errorf("failed to decode session_id: %w", err)
		}
		w.sessionID = res.SessionID
		w.offset += int64(len(chunk))
		return nil
	}

	// Append to existing upload session
	type appendCursor struct {
		SessionID string `json:"session_id"`
		Offset    int64  `json:"offset"`
	}
	type appendArgs struct {
		Cursor appendCursor `json:"cursor"`
		Close  bool         `json:"close"`
	}
	argsJSON, _ := json.Marshal(appendArgs{
		Cursor: appendCursor{SessionID: w.sessionID, Offset: w.offset},
		Close:  false,
	})

	// append_v2 is stateful (offset-checked): retry only on HTTP 429 rate limits, not 5xx/network errors
	resp, err := w.provider.doWithRetry(w.ctx, false, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(
			w.ctx,
			http.MethodPost,
			w.provider.contentURL+"/files/upload_session/append_v2",
			bytes.NewReader(chunk),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create upload_session/append request: %w", err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Dropbox-API-Arg", string(argsJSON))
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("upload_session/append failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("upload_session/append returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	w.offset += int64(len(chunk))
	return nil
}

// Abort discards buffered bytes and never calls upload_session/finish, so the
// existing file at targetPath is left untouched. Unfinished sessions expire on
// Dropbox's side automatically.
func (w *dropboxWriter) Abort() error {
	if w.closed {
		return nil
	}
	w.closed = true
	w.buf.Reset()
	return nil
}

func (w *dropboxWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true

	remaining := w.buf.Bytes()

	// If no session was started, upload entire file directly via /files/upload
	if w.sessionID == "" {
		type uploadArgs struct {
			Path       string `json:"path"`
			Mode       string `json:"mode"`
			Autorename bool   `json:"autorename"`
			Mute       bool   `json:"mute"`
		}
		argsJSON, _ := json.Marshal(uploadArgs{
			Path:       w.targetPath,
			Mode:       "overwrite",
			Autorename: false,
			Mute:       false,
		})

		resp, err := w.provider.doWithRetry(w.ctx, true, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(
				w.ctx,
				http.MethodPost,
				w.provider.contentURL+"/files/upload",
				bytes.NewReader(remaining),
			)
			if err != nil {
				return nil, fmt.Errorf("failed to create upload request: %w", err)
			}
			req.Header.Set("Content-Type", "application/octet-stream")
			req.Header.Set("Dropbox-API-Arg", string(argsJSON))
			return req, nil
		})
		if err != nil {
			return fmt.Errorf("upload failed: %w", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			return fmt.Errorf("upload returned HTTP %d: %s", resp.StatusCode, string(body))
		}
		return nil
	}

	// Finish upload session
	type finishCursor struct {
		SessionID string `json:"session_id"`
		Offset    int64  `json:"offset"`
	}
	type commitMeta struct {
		Path       string `json:"path"`
		Mode       string `json:"mode"`
		Autorename bool   `json:"autorename"`
		Mute       bool   `json:"mute"`
	}
	type finishArgs struct {
		Cursor finishCursor `json:"cursor"`
		Commit commitMeta   `json:"commit"`
	}

	argsJSON, _ := json.Marshal(finishArgs{
		Cursor: finishCursor{SessionID: w.sessionID, Offset: w.offset},
		Commit: commitMeta{
			Path:       w.targetPath,
			Mode:       "overwrite",
			Autorename: false,
			Mute:       false,
		},
	})

	// upload_session/finish is stateful: retry only on HTTP 429 rate limits
	resp, err := w.provider.doWithRetry(w.ctx, false, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(
			w.ctx,
			http.MethodPost,
			w.provider.contentURL+"/files/upload_session/finish",
			bytes.NewReader(remaining),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create upload_session/finish request: %w", err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Dropbox-API-Arg", string(argsJSON))
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("upload_session/finish failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("upload_session/finish returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	return nil
}

// NewWriter streams an object directly into Dropbox with zero local disk staging
func (d *DropboxProvider) NewWriter(ctx context.Context, objectName string) (io.WriteCloser, error) {
	targetPath := d.resolvePath(objectName)
	return &dropboxWriter{
		ctx:        ctx,
		provider:   d,
		targetPath: targetPath,
		buf:        bytes.NewBuffer(make([]byte, 0, d.chunkSize)),
		chunkSize:  d.chunkSize,
	}, nil
}

// NewReader downloads an object stream from Dropbox
func (d *DropboxProvider) NewReader(ctx context.Context, objectName string) (io.ReadCloser, error) {
	targetPath := d.resolvePath(objectName)
	type downloadArgs struct {
		Path string `json:"path"`
	}
	argsJSON, _ := json.Marshal(downloadArgs{Path: targetPath})

	resp, err := d.doWithRetry(ctx, true, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			d.contentURL+"/files/download",
			nil,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create download request: %w", err)
		}
		req.Header.Set("Dropbox-API-Arg", string(argsJSON))
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("download request failed: %w", err)
	}

	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, fmt.Errorf("file '%s' not found on Dropbox", objectName)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("download returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	return resp.Body, nil
}

// parseRetryAfter parses an HTTP Retry-After header (seconds or HTTP-date), clamped to maxDelay.
func parseRetryAfter(val string, maxDelay time.Duration) (time.Duration, bool) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(trimmed); err == nil {
		if secs <= 0 {
			return 0, false
		}
		d := time.Duration(secs) * time.Second
		if d > maxDelay {
			d = maxDelay
		}
		return d, true
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		d := time.Until(t)
		if d <= 0 {
			return 0, false
		}
		if d > maxDelay {
			d = maxDelay
		}
		return d, true
	}
	return 0, false
}

// doWithRetry executes an HTTP request with capped exponential backoff.
// Always retries HTTP 429; retries 5xx and transient transport errors only when retryTransient is true
// (so stateful operations like upload_session/append_v2 or move_v2 are never duplicated blindly).
func (d *DropboxProvider) doWithRetry(ctx context.Context, retryTransient bool, reqFactory func() (*http.Request, error)) (*http.Response, error) {
	const (
		maxAttempts = 4
		maxBackoff  = 30 * time.Second
	)
	backoff := 250 * time.Millisecond

	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := reqFactory()
		if err != nil {
			return nil, err
		}
		resp, err := d.client.Do(req)
		if err != nil {
			if !retryTransient || ctx.Err() != nil || attempt == maxAttempts-1 {
				return nil, err
			}
			sleepDelay := backoff
			timer := time.NewTimer(sleepDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		is429 := resp.StatusCode == http.StatusTooManyRequests
		is5xx := resp.StatusCode >= 500 && resp.StatusCode < 600
		if !is429 && (!retryTransient || !is5xx) {
			return resp, nil
		}
		if attempt == maxAttempts-1 {
			return resp, nil
		}

		sleepDelay := backoff
		if raDelay, ok := parseRetryAfter(resp.Header.Get("Retry-After"), maxBackoff); ok {
			sleepDelay = raDelay
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		timer := time.NewTimer(sleepDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
	return nil, ctx.Err()
}

// List returns objects inside the Castor root hierarchy matching prefix.
// Supports folder prefixes (e.g. "workstation"), file prefixes (e.g. "workstation/vault/a1b2c3d4"),
// and cases where a folder and sibling file share the same prefix (e.g. "ns/foo/" and "ns/foo.tar.zst.age").
func (d *DropboxProvider) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	cleanPrefix := strings.Trim(prefix, "/")
	folderPath := d.listFolderPath(cleanPrefix)

	entries, found, err := d.listFolderEntries(ctx, folderPath, true)
	if err != nil {
		return nil, err
	}

	var results []ObjectInfo
	if found {
		results = append(results, d.entriesToObjectInfos(entries, "")...)
	}

	// If cleanPrefix is non-empty, also check the parent folder non-recursively for
	// sibling files matching cleanPrefix (handles both file prefixes where folderPath
	// returned 409 AND folder shadowing where ns/foo/ coexists with ns/foo.tar.zst.age).
	if cleanPrefix != "" {
		parentPrefix := path.Dir(cleanPrefix)
		if parentPrefix == "." {
			parentPrefix = ""
		}
		parentFolder := d.listFolderPath(parentPrefix)
		parentEntries, parentFound, err := d.listFolderEntries(ctx, parentFolder, false)
		if err != nil {
			if found {
				return results, nil
			}
			return nil, err
		}
		if parentFound {
			siblingMatches := d.entriesToObjectInfos(parentEntries, cleanPrefix)
			if len(results) == 0 {
				results = siblingMatches
			} else if len(siblingMatches) > 0 {
				seen := make(map[string]bool, len(results))
				for _, r := range results {
					seen[r.Name] = true
				}
				for _, m := range siblingMatches {
					if !seen[m.Name] {
						results = append(results, m)
					}
				}
			}
		}
	}

	if results == nil {
		return []ObjectInfo{}, nil
	}
	return results, nil
}

type dropboxEntryItem struct {
	Tag            string `json:".tag"`
	Name           string `json:"name"`
	PathDisplay    string `json:"path_display"`
	Size           int64  `json:"size"`
	ServerModified string `json:"server_modified"`
}

func (d *DropboxProvider) listFolderEntries(ctx context.Context, folderPath string, recursive bool) ([]dropboxEntryItem, bool, error) {
	type listFolderArgs struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	type listFolderResponse struct {
		Entries []dropboxEntryItem `json:"entries"`
		Cursor  string             `json:"cursor"`
		HasMore bool               `json:"has_more"`
	}

	reqBody, _ := json.Marshal(listFolderArgs{
		Path:      folderPath,
		Recursive: recursive,
	})

	resp, err := d.doWithRetry(ctx, true, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			d.apiURL+"/files/list_folder",
			bytes.NewReader(reqBody),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create list_folder request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("list_folder request failed: %w", err)
	}
	defer resp.Body.Close()

	// Drain body on HTTP 409 and distinguish path not_found/not_folder from other conflict errors
	if resp.StatusCode == http.StatusConflict {
		body, _ := io.ReadAll(resp.Body)
		bodyStr := string(body)
		if strings.Contains(bodyStr, "not_found") || strings.Contains(bodyStr, "not_folder") || bodyStr == "" {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("list_folder returned HTTP 409: %s", bodyStr)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, false, fmt.Errorf("list_folder returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	var listRes listFolderResponse
	if err := json.NewDecoder(resp.Body).Decode(&listRes); err != nil {
		return nil, false, fmt.Errorf("failed to parse list_folder response: %w", err)
	}

	allEntries := append([]dropboxEntryItem(nil), listRes.Entries...)

	// Handle pagination if more pages exist
	for listRes.HasMore {
		type continueArgs struct {
			Cursor string `json:"cursor"`
		}
		contBody, _ := json.Marshal(continueArgs{Cursor: listRes.Cursor})

		contResp, err := d.doWithRetry(ctx, true, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				d.apiURL+"/files/list_folder/continue",
				bytes.NewReader(contBody),
			)
			if err != nil {
				return nil, fmt.Errorf("failed to create list_folder/continue request: %w", err)
			}
			req.Header.Set("Content-Type", "application/json")
			return req, nil
		})
		if err != nil {
			return nil, false, fmt.Errorf("list_folder/continue request failed: %w", err)
		}

		if contResp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(contResp.Body)
			contResp.Body.Close()
			return nil, false, fmt.Errorf("list_folder/continue returned HTTP %d: %s", contResp.StatusCode, string(body))
		}

		var contRes listFolderResponse
		err = json.NewDecoder(contResp.Body).Decode(&contRes)
		contResp.Body.Close()
		if err != nil {
			return nil, false, fmt.Errorf("failed to parse list_folder/continue response: %w", err)
		}

		allEntries = append(allEntries, contRes.Entries...)
		listRes = contRes
	}

	return allEntries, true, nil
}

func (d *DropboxProvider) entriesToObjectInfos(entries []dropboxEntryItem, filterPrefix string) []ObjectInfo {
	var results []ObjectInfo
	stripRoot := "/" + strings.Trim(d.folderPath, "/")
	if stripRoot == "/" {
		stripRoot = ""
	}
	stripRootLower := strings.ToLower(stripRoot)
	filterLower := strings.ToLower(filterPrefix)

	for _, e := range entries {
		if e.Tag != "file" {
			continue
		}
		objName := e.PathDisplay
		if stripRoot != "" && len(objName) > len(stripRoot) && objName[len(stripRoot)] == '/' &&
			strings.EqualFold(objName[:len(stripRoot)], stripRootLower) {
			objName = objName[len(stripRoot)+1:]
		} else {
			objName = strings.TrimPrefix(objName, "/")
		}

		if filterLower != "" {
			objLower := strings.ToLower(objName)
			// Match exact name, extension-delimited archive/meta files (<prefix>.tar.*, <prefix>.meta.*),
			// or nested paths (<prefix>/...) to prevent "work" from matching "workstation.tar.zst.age".
			if objLower != filterLower &&
				!strings.HasPrefix(objLower, filterLower+".") &&
				!strings.HasPrefix(objLower, filterLower+"/") {
				continue
			}
		}

		var updated time.Time
		if e.ServerModified != "" {
			if parsed, err := time.Parse(time.RFC3339, e.ServerModified); err == nil {
				updated = parsed
			}
		}

		results = append(results, ObjectInfo{
			Name:         objName,
			Size:         e.Size,
			Updated:      updated,
			StorageClass: "STANDARD",
		})
	}

	return results
}

// Delete removes an object from Dropbox
func (d *DropboxProvider) Delete(ctx context.Context, objectName string) error {
	targetPath := d.resolvePath(objectName)

	type deleteArgs struct {
		Path string `json:"path"`
	}
	bodyJSON, _ := json.Marshal(deleteArgs{Path: targetPath})

	resp, err := d.doWithRetry(ctx, true, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			d.apiURL+"/files/delete_v2",
			bytes.NewReader(bodyJSON),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create delete request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("delete request failed: %w", err)
	}
	defer resp.Body.Close()

	// Idempotent: 409 conflict usually means path not found
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusNotFound {
		return nil
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	return nil
}

// Move renames or moves an object server-side in Dropbox
func (d *DropboxProvider) Move(ctx context.Context, oldName, newName string) error {
	fromPath := d.resolvePath(oldName)
	toPath := d.resolvePath(newName)

	type moveArgs struct {
		FromPath   string `json:"from_path"`
		ToPath     string `json:"to_path"`
		Autorename bool   `json:"autorename"`
	}
	bodyJSON, _ := json.Marshal(moveArgs{
		FromPath:   fromPath,
		ToPath:     toPath,
		Autorename: false,
	})

	// move_v2 is stateful: retry only on HTTP 429 rate limits
	resp, err := d.doWithRetry(ctx, false, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			d.apiURL+"/files/move_v2",
			bytes.NewReader(bodyJSON),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create move request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("move request failed from '%s' to '%s': %w", oldName, newName, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("move returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	return nil
}
