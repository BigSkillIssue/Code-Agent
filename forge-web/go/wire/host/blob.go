package host

import (
	"errors"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// BlobApp is the app of a node's blob jobs, so they run one after the other.
const BlobApp = "blobs"

// MaxBlob is the largest blob a storage node keeps: 50 GiB.
const MaxBlob int64 = 50 << 30

// BlobRef names one blob: its id, whose it is, and the size and SHA-256 of its sealed bytes. The id and
// the owner become folder names on the node, hence the strict patterns and no unknown fields.
type BlobRef struct {
	ID     string `json:"id" wire:"required"`
	Owner  string `json:"owner" wire:"required"` // a project id
	Size   int64  `json:"size" wire:"required"`  // int64: 50 GiB does not fit a 32-bit int
	SHA256 string `json:"sha256" wire:"required"`
}

// UnmarshalJSON reads the blob and refuses unknown fields, as Python's extra="forbid".
func (b *BlobRef) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, b, BlobRef{}, wire.ForbidExtra)
}

// MarshalJSON writes every field.
func (b BlobRef) MarshalJSON() ([]byte, error) { return wire.Encode(b) }

// Validate checks the blob as the Python model does.
func (b *BlobRef) Validate() error {
	return errors.Join(
		wire.Match("id", b.ID, hex32),
		wire.Match("owner", b.Owner, owner),
		wire.Between("size", b.Size, 0, MaxBlob),
		wire.Match("sha256", b.SHA256, lower64),
	)
}
