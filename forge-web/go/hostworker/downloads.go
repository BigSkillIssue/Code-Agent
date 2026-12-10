package hostworker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// Where the Windows apps' downloads go, and the manifest of a folder's checked files.
const (
	DownloadsRoot = "/var/lib/caddy/forge-downloads" // Caddy reads it; the worker writes it
	Manifest      = ".files.json"                    // {name: SHA-256 upper case}
)

// Downloads keeps every app's download folder in step with Forge Web. The files are fetched with the
// host token and served by Caddy at https://<app>/downloads/windows/<file>, so a product's program is never
// served from Forge Web's own domain. A folder is replaced only once all its new files are there and
// checked; an app that offers nothing any more loses its folder.
type Downloads struct {
	API  *API
	Root string
	Log  *slog.Logger // nil: slog.Default()
}

// NewDownloads keeps the downloads under root.
func NewDownloads(api *API, root string) *Downloads {
	return &Downloads{API: api, Root: root}
}

// Folder is where Caddy serves an app's downloads: <Root>/<app>/windows.
func (d *Downloads) Folder(app string) string { return filepath.Join(d.Root, app, "windows") }

// Offered is the app's folder, when it holds a checked release (a manifest).
func (d *Downloads) Offered(app string) (string, bool) {
	// Lstat all the way down: a folder behind a link is never handed to Caddy (stricter than Python).
	folder := d.Folder(app)
	for _, dir := range []string{filepath.Join(d.Root, app), folder} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return "", false
		}
	}
	info, err := os.Lstat(filepath.Join(folder, Manifest))
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return folder, true
}

// Sync fetches what changed and removes what is no longer offered: GET /api/host/downloads (an error for
// status >= 400 or an invalid list), then every app whose manifest differs from the list is fetched into
// <Root>/<app>/.windows.new, checked and swapped in via .windows.old. A failed app keeps its old folder, is
// logged ("the downloads of <app> stay as they were: ...") and does not stop the others. Folders under
// Root of apps that offer nothing are removed; files there are left.
//
// Stricter than Python, which follows links: the worker runs as root in a folder Caddy's user may write,
// so a Root that is a symlink is refused, every change goes through os.Root (nothing outside Root is
// reached), and an app folder that is a link is neither written into nor removed.
func (d *Downloads) Sync(ctx context.Context) error {
	root, err := d.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	var listed host.DownloadsList
	if err := d.API.callJSON(ctx, http.MethodGet, "/api/host/downloads", nil, &listed); err != nil {
		return err
	}
	if err := listed.Validate(); err != nil {
		return fmt.Errorf("the downloads list is not valid: %w", err)
	}
	wanted := map[string]bool{}
	for _, entry := range listed.Apps {
		if err := d.keep(ctx, root, entry); err != nil {
			d.log().Warn(fmt.Sprintf("the downloads of %s stay as they were: %s", entry.App, err))
		}
		if len(entry.Files) > 0 {
			wanted[entry.App] = true
		}
	}
	return removeUnwanted(root, wanted)
}

// openRoot makes Root if need be (0755, for Caddy) and opens it; a Root that is a link is refused.
func (d *Downloads) openRoot() (*os.Root, error) {
	info, err := os.Lstat(d.Root)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(d.Root, 0o755); err != nil {
			return nil, err
		}
		info, err = os.Lstat(d.Root)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder of its own (a link?); the downloads are left as they are", d.Root)
	}
	root, err := os.OpenRoot(d.Root)
	if err != nil {
		return nil, err
	}
	if err := root.Chmod(".", 0o755); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

// removeUnwanted removes the folders under Root of apps that offer nothing; links and files stay.
func removeUnwanted(root *os.Root, wanted map[string]bool) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() && !wanted[e.Name()] {
			errs = append(errs, root.RemoveAll(e.Name()))
		}
	}
	return errors.Join(errs...)
}

// keep makes one app's folder hold exactly the files Forge Web lists.
func (d *Downloads) keep(ctx context.Context, root *os.Root, entry host.AppDownloads) error {
	want := map[string]string{}
	for _, f := range entry.Files {
		want[f.Name] = f.SHA256
	}
	if len(want) == 0 || maps.Equal(held(root, filepath.Join(entry.App, "windows")), want) {
		return nil
	}
	if info, err := root.Lstat(entry.App); err == nil && !info.IsDir() {
		return fmt.Errorf("%s is not a folder of its own (a link?)", entry.App)
	}
	fresh := filepath.Join(entry.App, ".windows.new")
	if err := root.RemoveAll(fresh); err != nil {
		return err
	}
	if err := d.fill(ctx, root, entry, want); err != nil {
		_ = root.RemoveAll(fresh) // nothing half-checked is ever served
		return err
	}
	names := slices.Sorted(maps.Keys(want))
	d.log().Info(fmt.Sprintf("the downloads of %s are now %s", entry.App, strings.Join(names, ", ")))
	return nil
}

// fill fetches and checks every file into <app>/.windows.new, writes its manifest and swaps it in.
func (d *Downloads) fill(ctx context.Context, root *os.Root, entry host.AppDownloads, want map[string]string) error {
	fresh := filepath.Join(entry.App, ".windows.new")
	for _, dir := range []string{entry.App, fresh} {
		if err := publicDir(root, dir); err != nil {
			return err
		}
	}
	for _, file := range entry.Files {
		if err := d.fetch(ctx, root, entry.App, file, filepath.Join(fresh, file.Name)); err != nil {
			return err
		}
	}
	manifest, err := json.Marshal(want)
	if err != nil {
		return err
	}
	if err := root.WriteFile(filepath.Join(fresh, Manifest), manifest, 0o644); err != nil {
		return err
	}
	return swap(root, filepath.Join(entry.App, "windows"), fresh, filepath.Join(entry.App, ".windows.old"))
}

// swap puts fresh where folder is; the old folder goes away only once the new one is in place.
func swap(root *os.Root, folder, fresh, old string) error {
	if err := root.RemoveAll(old); err != nil {
		return err
	}
	_, statErr := root.Lstat(folder)
	had := statErr == nil
	if had {
		if err := root.Rename(folder, old); err != nil {
			return err
		}
	}
	if err := root.Rename(fresh, folder); err != nil {
		if had {
			_ = root.Rename(old, folder) // the old release stays served
		}
		return err
	}
	return root.RemoveAll(old)
}

// held are the checked files a folder holds, by name (none when its manifest is missing or broken).
func held(root *os.Root, folder string) map[string]string {
	data, err := root.ReadFile(filepath.Join(folder, Manifest))
	if err != nil {
		return map[string]string{}
	}
	var found map[string]string
	if json.Unmarshal(data, &found) != nil || found == nil {
		return map[string]string{}
	}
	return found
}

// fetch downloads one file into target (0644), checked against its size and SHA-256 as it arrives. Forge
// Web lists the hash in upper case, as Windows prints it.
func (d *Downloads) fetch(ctx context.Context, root *os.Root, app string, file host.DownloadFile, target string) error {
	ctx, cancel := context.WithTimeout(ctx, fileWait)
	defer cancel()
	path := "/api/host/downloads/" + url.PathEscape(app) + "/" + url.PathEscape(file.Name)
	resp, err := d.API.call(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, hasher), io.LimitReader(resp.Body, file.Size+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	switch {
	case err != nil:
		return err
	case size > file.Size:
		return fmt.Errorf("%s is larger than Forge Web said", file.Name)
	case size != file.Size || strings.ToUpper(hexSum(hasher)) != file.SHA256:
		return fmt.Errorf("%s is not the file Forge Web described", file.Name)
	}
	return root.Chmod(target, 0o644)
}

// publicDir makes a folder under root Caddy may read (0755, whatever the umask).
func publicDir(root *os.Root, dir string) error {
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return root.Chmod(dir, 0o755)
}

func (d *Downloads) log() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}
