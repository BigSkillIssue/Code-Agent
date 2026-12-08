package devicewire

import (
	"errors"
	"regexp"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// MaxText is how many characters of a UI tree or a message an answer hands back; MaxImageB64 how many
// characters of base64 a screenshot may have.
const (
	MaxText     = 50_000
	MaxImageB64 = 8_000_000
)

// DevicePlatform is the device a session runs on.
type DevicePlatform string

// The platforms, in Python's order.
const (
	PlatformAndroid DevicePlatform = "android"
	PlatformWindows DevicePlatform = "windows"
)

// DevicePlatforms are all values of DevicePlatform.
var DevicePlatforms = []DevicePlatform{PlatformAndroid, PlatformWindows}

// ActionKind is what the agent does on the device.
type ActionKind string

// The action kinds, in Python's order.
const (
	Tap        ActionKind = "tap"
	Type       ActionKind = "type"
	Swipe      ActionKind = "swipe"
	Press      ActionKind = "key"
	Screenshot ActionKind = "screenshot"
	Read       ActionKind = "read"
	Stop       ActionKind = "stop"
)

// ActionKinds are all values of ActionKind.
var ActionKinds = []ActionKind{Tap, Type, Swipe, Press, Screenshot, Read, Stop}

// Key is a key the agent presses.
type Key string

// The keys, in Python's order.
const (
	KeyBack   Key = "back"
	KeyHome   Key = "home"
	KeyEnter  Key = "enter"
	KeyTab    Key = "tab"
	KeyEscape Key = "escape"
	KeyMenu   Key = "menu"
	KeyDelete Key = "delete"
)

// Keys are all values of Key.
var Keys = []Key{KeyBack, KeyHome, KeyEnter, KeyTab, KeyEscape, KeyMenu, KeyDelete}

// Direction is where a swipe goes.
type Direction string

// The directions, in Python's order.
const (
	Up    Direction = "up"
	Down  Direction = "down"
	Left  Direction = "left"
	Right Direction = "right"
)

// Directions are all values of Direction.
var Directions = []Direction{Up, Down, Left, Right}

// MediaType is the format of a screenshot.
type MediaType string

// The media types, in Python's order.
const (
	PNG  MediaType = "image/png"
	JPEG MediaType = "image/jpeg"
)

// MediaTypes are all values of MediaType.
var MediaTypes = []MediaType{PNG, JPEG}

// The patterns of device_wire. Go's `$` matches only at the very end, so no final line break passes.
var (
	hex32   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	appName = regexp.MustCompile(`^$|^[a-z0-9][a-z0-9-]{0,62}$`)
	pkg     = regexp.MustCompile(`^$|^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
)

// DeviceOffer is a session for this worker: which app, built how, for how long.
type DeviceOffer struct {
	ID       string         `json:"id" wire:"required"`
	Platform DevicePlatform `json:"platform" wire:"required"`
	Project  string         `json:"project" wire:"required"` // a hash, never the project's id
	App      string         `json:"app"`                     // its name on its host
	// Package is the Android application ID ("": find it), never more than a Java package name.
	Package     string `json:"package"`
	BuildImage  string `json:"build_image"`  // Gradle's image (Android)
	DeviceImage string `json:"device_image"` // the emulator's image (Android)
	// The limits are seconds as floats, as in Python; no time.Duration, which travels as nanoseconds.
	StartTimeoutS float64 `json:"start_timeout_s"` // build, boot and launch
	MaxS          float64 `json:"max_s"`           // the whole session
}

// UnmarshalJSON reads the offer with Python's defaults for what is not sent.
func (o *DeviceOffer) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, o, DeviceOffer{StartTimeoutS: 900, MaxS: 1800}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (o DeviceOffer) MarshalJSON() ([]byte, error) { return wire.Encode(o) }

// Validate checks the offer as the Python model does.
func (o *DeviceOffer) Validate() error {
	return errors.Join(
		wire.Match("id", o.ID, hex32),
		wire.OneOf("platform", o.Platform, DevicePlatforms),
		wire.Match("project", o.Project, hex32),
		wire.Match("app", o.App, appName),
		wire.MaxLen("package", o.Package, 255), wire.Match("package", o.Package, pkg),
		wire.MaxLen("build_image", o.BuildImage, 400),
		wire.MaxLen("device_image", o.DeviceImage, 400),
		wire.Positive("start_timeout_s", o.StartTimeoutS, 7200),
		wire.Positive("max_s", o.MaxS, 14_400),
	)
}

// DevicePoll is a session, or nothing yet (ask again).
type DevicePoll struct {
	Session *DeviceOffer `json:"session"`
}

// UnmarshalJSON reads the poll answer with Python's defaults for what is not sent.
func (p *DevicePoll) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, p, DevicePoll{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (p DevicePoll) MarshalJSON() ([]byte, error) { return wire.Encode(p) }

// Validate checks the session, if any, as the Python model does.
func (p *DevicePoll) Validate() error {
	if p.Session == nil {
		return nil
	}
	return wire.Field("session", p.Session.Validate())
}

// DeviceAction is one thing the agent does on the device. Points are pixels of the last screenshot.
type DeviceAction struct {
	Seq       int        `json:"seq" wire:"required"`
	Kind      ActionKind `json:"kind" wire:"required"`
	X         *int       `json:"x"`
	Y         *int       `json:"y"`
	Target    string     `json:"target"` // visible text or accessibility name
	Text      string     `json:"text"`
	Submit    bool       `json:"submit"` // press Enter after typing
	Direction *Direction `json:"direction"`
	Key       *Key       `json:"key"`
}

// UnmarshalJSON reads the action with Python's defaults for what is not sent.
func (a *DeviceAction) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, a, DeviceAction{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (a DeviceAction) MarshalJSON() ([]byte, error) { return wire.Encode(a) }

// Validate checks the action as the Python model does.
func (a *DeviceAction) Validate() error {
	errs := []error{
		wire.AtLeast("seq", a.Seq, 1),
		wire.OneOf("kind", a.Kind, ActionKinds),
		wire.MaxLen("target", a.Target, 500),
		wire.MaxLen("text", a.Text, 5_000),
	}
	if a.X != nil {
		errs = append(errs, wire.Between("x", *a.X, 0, 20_000))
	}
	if a.Y != nil {
		errs = append(errs, wire.Between("y", *a.Y, 0, 20_000))
	}
	if a.Direction != nil {
		errs = append(errs, wire.OneOf("direction", *a.Direction, Directions))
	}
	if a.Key != nil {
		errs = append(errs, wire.OneOf("key", *a.Key, Keys))
	}
	return errors.Join(errs...)
}

// DeviceNext is the next action, or nothing yet (ask again).
type DeviceNext struct {
	Action *DeviceAction `json:"action"`
	Ended  bool          `json:"ended"` // the session is over: stop the device
}

// UnmarshalJSON reads the answer with Python's defaults for what is not sent.
func (n *DeviceNext) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, n, DeviceNext{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (n DeviceNext) MarshalJSON() ([]byte, error) { return wire.Encode(n) }

// Validate checks the action, if any, as the Python model does.
func (n *DeviceNext) Validate() error {
	if n.Action == nil {
		return nil
	}
	return wire.Field("action", n.Action.Validate())
}

// DeviceAnswer is what an action did: a line of text and the screen afterwards (seq 0: the app started).
type DeviceAnswer struct {
	Seq  int    `json:"seq" wire:"required"`
	OK   bool   `json:"ok" wire:"required"` // must be sent: a false never said is no answer
	Text string `json:"text"`
	// ImageB64 stays a string, not []byte: its limit counts characters of base64, as in Python.
	ImageB64  string    `json:"image_b64"`
	MediaType MediaType `json:"media_type"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	Error     string    `json:"error"`
	Hint      string    `json:"hint"`
}

// UnmarshalJSON reads the answer with Python's defaults for what is not sent.
func (a *DeviceAnswer) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, a, DeviceAnswer{MediaType: PNG}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (a DeviceAnswer) MarshalJSON() ([]byte, error) { return wire.Encode(a) }

// Validate checks the answer as the Python model does.
func (a *DeviceAnswer) Validate() error {
	return errors.Join(
		wire.AtLeast("seq", a.Seq, 0),
		wire.MaxLen("text", a.Text, MaxText),
		wire.MaxLen("image_b64", a.ImageB64, MaxImageB64),
		wire.OneOf("media_type", a.MediaType, MediaTypes),
		wire.Between("width", a.Width, 0, 20_000),
		wire.Between("height", a.Height, 0, 20_000),
		wire.MaxLen("error", a.Error, 2_000),
		wire.MaxLen("hint", a.Hint, 2_000),
	)
}
