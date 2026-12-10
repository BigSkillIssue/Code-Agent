package winworker

import (
	"archive/zip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ZipApp packs the published app in publish as app/... (deflated, slash paths, links left out: nothing from
// outside the folder) and the icon, if any, as icon.ico into target; the ZIP's size in bytes.
func ZipApp(publish, icon, target string) (int64, error) {
	return writeZip(target, func(archive *zip.Writer) error {
		err := filepath.WalkDir(publish, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			// WalkDir never enters a link; a junction shows as irregular and is neither entered nor packed.
			if !entry.Type().IsRegular() || reparsePoint(path) {
				return nil
			}
			rel, err := filepath.Rel(publish, path)
			if err != nil {
				return err
			}
			return addFile(archive, path, "app/"+filepath.ToSlash(rel), zip.Deflate)
		})
		if err != nil || icon == "" {
			return err
		}
		return addFile(archive, icon, "icon.ico", zip.Deflate)
	})
}

// ZipRelease packs the release's files in the order of names, flat and stored (they are packed already),
// into target; the ZIP's size in bytes.
func ZipRelease(release string, names []string, target string) (int64, error) {
	return writeZip(target, func(archive *zip.Writer) error {
		for _, name := range names {
			if err := addFile(archive, filepath.Join(release, name), name, zip.Store); err != nil {
				return err
			}
		}
		return nil
	})
}

// writeZip makes the ZIP at target with fill; its size. A ZIP that fails half way is removed.
func writeZip(target string, fill func(*zip.Writer) error) (int64, error) {
	out, err := os.Create(target)
	if err != nil {
		return 0, err
	}
	archive := zip.NewWriter(out)
	err = fill(archive)
	if err == nil {
		err = archive.Close()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(target)
		return 0, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// addFile adds the file at path to the ZIP as name.
func addFile(archive *zip.Writer, path, name string, method uint16) error {
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	header := &zip.FileHeader{Name: name, Method: method, Modified: info.ModTime()}
	header.SetMode(0o644)
	writer, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = io.Copy(writer, source)
	return err
}

// UnzipApp unpacks the published app a pack job got: the entries under app/ into publish, and icon.ico (up
// to MaxIcon bytes) to icon; icon's path, or "" when the app came without one. Every entry's size, as the ZIP
// declares it, counts towards MaxUnpacked before it is read (archive/zip holds each entry to its declared
// size), and it takes at most MaxEntries entries. Every failure is a SourceError.
func UnzipApp(archive, publish, icon string) (string, error) {
	found, err := zip.OpenReader(archive)
	if err != nil {
		return "", sourceError("the published app cannot be unpacked: %v", err)
	}
	defer found.Close()
	if len(found.File) > MaxEntries {
		return "", sourceError("the published app cannot be unpacked: it has more than %d entries", MaxEntries)
	}
	var total uint64
	hasIcon := false
	for _, entry := range found.File {
		if strings.HasSuffix(entry.Name, "/") {
			continue
		}
		total += entry.UncompressedSize64
		if entry.UncompressedSize64 > uint64(MaxUnpacked) || total > uint64(MaxUnpacked) {
			return "", sourceError("the published app is larger than a pack job takes")
		}
		target := icon
		if entry.Name == "icon.ico" && entry.UncompressedSize64 <= uint64(MaxIcon) {
			hasIcon = true
		} else {
			parts, err := SafeParts(entry.Name)
			if err != nil {
				return "", err
			}
			target = filepath.Join(append([]string{publish}, parts...)...)
		}
		if err := unzipEntry(entry, target); err != nil {
			return "", sourceError("the published app cannot be unpacked: %v", err)
		}
	}
	if !hasIcon {
		return "", nil
	}
	return icon, nil
}

// unzipEntry writes one entry of a ZIP to target.
func unzipEntry(entry *zip.File, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	source, err := entry.Open()
	if err != nil {
		return err
	}
	defer source.Close()
	return writeEntry(target, source)
}
