package win

// ReleaseFile is one file Velopack makes for a release, and whether a release must have it.
type ReleaseFile struct {
	Name     string
	Required bool
}

// ReleaseFiles are the files of a Velopack release of the app packID at version, in the order of Python's
// release_files: the installer, the portable ZIP, the full package and the release list must be there; the
// asset list and the legacy RELEASES file may be missing. A slice, not a map, so the order (which the upload's
// ZIP follows) is stable; every call returns a slice of its own.
func ReleaseFiles(packID, version string) []ReleaseFile {
	return []ReleaseFile{
		{Name: packID + "-win-Setup.exe", Required: true},
		{Name: packID + "-win-Portable.zip", Required: true},
		{Name: packID + "-" + version + "-full.nupkg", Required: true},
		{Name: "releases.win.json", Required: true},
		{Name: "assets.win.json", Required: false},
		{Name: "RELEASES", Required: false},
	}
}
