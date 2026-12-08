package host

import (
	"errors"
	"fmt"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// JoinRequest is what a new server trades its one-time join code for its token with
// (POST /api/host/join). Unknown fields are refused, as Python's extra="forbid".
type JoinRequest struct {
	Code        string  `json:"code" wire:"required"`
	PublicKey   string  `json:"public_key" wire:"required"`    // X25519: its secrets are sealed to it
	WGPublicKey string  `json:"wg_public_key" wire:"required"` // its WireGuard key (`wg pubkey`)
	Endpoint    *string `json:"endpoint"`                      // where peers reach it
}

// UnmarshalJSON reads the request and refuses unknown fields.
func (r *JoinRequest) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, r, JoinRequest{}, wire.ForbidExtra)
}

// MarshalJSON writes every field.
func (r JoinRequest) MarshalJSON() ([]byte, error) { return wire.Encode(r) }

// Validate checks the request as the Python model does: two keys of 32 bytes, an endpoint if any.
func (r *JoinRequest) Validate() error {
	errs := []error{
		wire.MaxLen("code", r.Code, 200),
		wire.MaxLen("public_key", r.PublicKey, 100), key("public_key", r.PublicKey),
		wire.MaxLen("wg_public_key", r.WGPublicKey, 100), key("wg_public_key", r.WGPublicKey),
	}
	if r.Endpoint != nil {
		errs = append(errs, wire.MaxLen("endpoint", *r.Endpoint, 300), endpoint("endpoint", *r.Endpoint))
	}
	return errors.Join(errs...)
}

// key is Python's a_key: 32 bytes of base64.
func key(field, value string) error {
	if !wire.Key32(value) {
		return fmt.Errorf("%s must be a key of 32 bytes in base64", field)
	}
	return nil
}

// endpoint is Python's an_endpoint: an address and a port.
func endpoint(field, value string) error {
	if !wire.EndpointOK(value) {
		return fmt.Errorf("%s must be IP:PORT, [IPv6]:PORT or a host name with :PORT", field)
	}
	return nil
}

// JoinAnswer is the host's token, answered this once, with its id, name and roles.
type JoinAnswer struct {
	HostID string `json:"host_id" wire:"required"`
	Name   string `json:"name" wire:"required"`
	// Roles are not filtered as in PollAnswer: an unknown role here is an error, as in Python.
	Roles []Role `json:"roles" wire:"required"`
	Token string `json:"token" wire:"required"`
}

// UnmarshalJSON reads the answer; every field is required.
func (a *JoinAnswer) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, a, JoinAnswer{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (a JoinAnswer) MarshalJSON() ([]byte, error) { return wire.Encode(a) }

// Validate checks the answer as the Python model does.
func (a *JoinAnswer) Validate() error {
	errs := []error{
		wire.Match("host_id", a.HostID, hostID),
		wire.MaxLen("name", a.Name, 200),
		wire.Items("roles", len(a.Roles), 1, len(Roles)),
		wire.MaxLen("token", a.Token, 200),
	}
	for i, r := range a.Roles {
		errs = append(errs, wire.OneOf(fmt.Sprintf("roles[%d]", i), r, Roles))
	}
	return errors.Join(errs...)
}

// SealedSecrets are a release's secrets, sealed to one host's X25519 key. Only the shape is here; sealing
// and opening belong to the crypto package. The fields stay base64 strings (not []byte), because the
// limits count characters of the text, as in Python.
type SealedSecrets struct {
	Ephemeral string `json:"ephemeral" wire:"required"` // the sender's one-time public key
	Nonce     string `json:"nonce" wire:"required"`
	Sealed    string `json:"sealed" wire:"required"`
}

// UnmarshalJSON reads the box; every field is required.
func (s *SealedSecrets) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, s, SealedSecrets{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (s SealedSecrets) MarshalJSON() ([]byte, error) { return wire.Encode(s) }

// Validate checks the lengths as the Python model does (it checks no more: opening the box does).
func (s *SealedSecrets) Validate() error {
	return errors.Join(
		wire.MaxLen("ephemeral", s.Ephemeral, 100),
		wire.MaxLen("nonce", s.Nonce, 40),
		wire.MaxLen("sealed", s.Sealed, 200_000),
	)
}

// DownloadFile is one file an app's website offers for download, with its size and SHA-256.
type DownloadFile struct {
	Name string `json:"name" wire:"required"`
	Size int64  `json:"size" wire:"required"`
	// SHA256 is upper-case hex, as Windows prints it (a blob's is lower case).
	SHA256 string `json:"sha256" wire:"required"`
}

// UnmarshalJSON reads the file; every field is required.
func (f *DownloadFile) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, f, DownloadFile{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (f DownloadFile) MarshalJSON() ([]byte, error) { return wire.Encode(f) }

// Validate checks the file as the Python model does.
func (f *DownloadFile) Validate() error {
	return errors.Join(
		wire.Match("name", f.Name, file),
		wire.AtLeast("size", f.Size, 0),
		wire.Match("sha256", f.SHA256, upper64),
	)
}

// AppDownloads are the files one app on this host offers (its Windows app's newest release).
type AppDownloads struct {
	App   string         `json:"app" wire:"required"`
	Files []DownloadFile `json:"files" wire:"required"`
}

// UnmarshalJSON reads the app's files; every field is required.
func (a *AppDownloads) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, a, AppDownloads{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (a AppDownloads) MarshalJSON() ([]byte, error) { return wire.Encode(a) }

// Validate checks the app's files as the Python model does.
func (a *AppDownloads) Validate() error {
	errs := []error{wire.Match("app", a.App, slug), wire.Items("files", len(a.Files), 0, 10)}
	for i := range a.Files {
		errs = append(errs, wire.Field(fmt.Sprintf("files[%d]", i), a.Files[i].Validate()))
	}
	return errors.Join(errs...)
}

// DownloadsList is what every app on this host offers (GET /api/host/downloads).
type DownloadsList struct {
	Apps []AppDownloads `json:"apps"`
}

// UnmarshalJSON reads the list with Python's defaults for what is not sent.
func (l *DownloadsList) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, l, DownloadsList{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (l DownloadsList) MarshalJSON() ([]byte, error) { return wire.Encode(l) }

// Validate checks every app's files as the Python model does.
func (l *DownloadsList) Validate() error {
	var errs []error
	for i := range l.Apps {
		errs = append(errs, wire.Field(fmt.Sprintf("apps[%d]", i), l.Apps[i].Validate()))
	}
	return errors.Join(errs...)
}
