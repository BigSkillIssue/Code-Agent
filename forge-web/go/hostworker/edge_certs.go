package hostworker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// edgeDomains is where the edge remembers the own domains it has seen, in the data folder: a domain that is
// given up is no longer in any app's folder.
const edgeDomains = "edge-domains.json"

// forgetCertificates removes, after a successful load, the certificates and keys of deleted apps and of own
// domains no app has any more. Trouble is only logged: the apps are served either way.
func (e *Edge) forgetCertificates() {
	if e.Certificates == "" || e.Data == "" { // without the data folder every app would look deleted
		return
	}
	folders, err := appFolders(e.Data)
	if err != nil {
		e.log().Warn("the certificates stay as they are: " + err.Error())
		return
	}
	kept := map[string]bool{}
	for _, folder := range folders {
		for _, domain := range SavedDomains(folder) {
			kept[domain] = true
		}
	}
	record := filepath.Join(e.Data, edgeDomains)
	recorded, given := givenUp(record, kept)
	err = e.removeCertificates(func(name string) bool {
		// Never one that is in use: an own domain may also be the name of an app's host.
		return !e.Allowed(name) && !kept[name] && (given[name] || e.isDeletedApp(name))
	})
	if err != nil {
		e.log().Warn("some certificates could not be removed: " + oneLine(err))
		maps.Copy(kept, given) // remembered, so that the next refresh tries again
	}
	text, err := json.Marshal(append([]string{}, slices.Sorted(maps.Keys(kept))...))
	if err == nil && !bytes.Equal(text, recorded) {
		err = writeAtomic(record, text)
	}
	if err != nil {
		e.log().Warn("the apps' own domains could not be remembered: " + err.Error())
	}
}

// givenUp are the recorded domains that are not kept any more, and the record as it is. A record that is missing
// or broken names none, and so does a recorded name that is no plain domain.
func givenUp(record string, kept map[string]bool) (recorded []byte, given map[string]bool) {
	given = map[string]bool{}
	recorded, err := os.ReadFile(record)
	var before []string
	if err != nil || json.Unmarshal(recorded, &before) != nil {
		return recorded, given
	}
	for _, domain := range before {
		if !kept[domain] && wire.PlainDomain(domain) {
			given[domain] = true
		}
	}
	return recorded, given
}

// isDeletedApp says whether a name is the host of an app under the apps domain whose folder is gone. Only a
// folder that is certainly not there counts.
func (e *Edge) isDeletedApp(name string) bool {
	below, ok := strings.CutSuffix(strings.ToLower(name), "."+plainAppsDomain(e.AppsDomain))
	if !ok {
		return false
	}
	app, staging := strings.CutSuffix(below, ".staging")
	env := host.Production
	if staging {
		env = host.Staging
	}
	if !appSlug.MatchString(app) {
		return false
	}
	info, err := os.Stat(filepath.Join(e.Data, "apps", app+"-"+string(env)))
	return errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir()
}

// removeCertificates removes certificates/<issuer>/<name> in Caddy's storage for every name that is gone. The
// worker is root and Caddy's user can write there, so everything goes through os.Root and no link is followed,
// neither the storage itself nor one below it.
func (e *Edge) removeCertificates(gone func(name string) bool) error {
	info, err := os.Lstat(e.Certificates)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // Caddy has no certificate yet
	}
	if err != nil {
		return err
	}
	storage, err := sameFolder(info, e.Certificates, os.OpenRoot)
	if err != nil {
		return err
	}
	defer storage.Close()
	certificates, err := subFolder(storage, "certificates")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer certificates.Close()
	issuers, err := fs.ReadDir(certificates.FS(), ".")
	errs := []error{err}
	for _, issuer := range issuers {
		if issuer.IsDir() {
			errs = append(errs, removeOfIssuer(certificates, issuer.Name(), gone))
		}
	}
	return errors.Join(errs...)
}

// removeOfIssuer removes one issuer's certificates whose name is gone.
func removeOfIssuer(certificates *os.Root, name string, gone func(name string) bool) error {
	issuer, err := subFolder(certificates, name)
	if err != nil {
		return err
	}
	defer issuer.Close()
	entries, err := fs.ReadDir(issuer.FS(), ".")
	errs := []error{err}
	for _, entry := range entries {
		if entry.IsDir() && gone(entry.Name()) {
			errs = append(errs, issuer.RemoveAll(entry.Name()))
		}
	}
	return errors.Join(errs...)
}

// subFolder opens a folder inside root that is no link; os.Root alone follows links that stay inside.
func subFolder(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	return sameFolder(info, name, root.OpenRoot)
}

// sameFolder opens the folder info is of. It compares what it opened with info, since a link could have taken the
// folder's place in between.
func sameFolder(info fs.FileInfo, name string, open func(string) (*os.Root, error)) (*os.Root, error) {
	refused := fmt.Errorf("%s is not a folder of its own (a link?)", name)
	if !info.IsDir() {
		return nil, refused
	}
	root, err := open(name)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, refused
	}
	return root, nil
}
