package devicewire_test

import (
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

const project = "0123456789abcdef0123456789abcdef"

var action = object{"seq": 1, "kind": "tap", "x": 10, "y": 20}
var offer = object{"id": jobID, "platform": "android", "project": project}

// TestDeviceActionLimits: points up to 20000, text up to 5000 code points (an emoji is one, four
// bytes in UTF-8, two UTF-16 units in JSON).
func TestDeviceActionLimits(t *testing.T) {
	cases := []struct {
		field string
		value any
		ok    bool
	}{
		{"x", 20000, true}, {"x", 0, true}, {"x", 20001, false}, {"x", -1, false}, {"x", nil, true},
		{"y", 20000, true}, {"y", -1, false},
		{"text", strings.Repeat("😀", 5000), true}, {"text", strings.Repeat("é", 5000), true},
		{"text", strings.Repeat("😀", 5001), false},
		{"target", strings.Repeat("😀", 500), true}, {"target", strings.Repeat("😀", 501), false},
		{"seq", 1, true}, {"seq", 0, false},
		{"kind", "drag", false}, {"direction", "diagonal", false}, {"key", "power", false},
		{"direction", "up", true}, {"key", "back", true}, {"direction", nil, true}, {"key", nil, true},
	}
	for _, c := range cases {
		if err := check[devicewire.DeviceAction](with(action, c.field, c.value)); (err == nil) != c.ok {
			t.Errorf("%s %.20v: error %v, want ok=%v", c.field, c.value, err, c.ok)
		}
	}
	got := dump[devicewire.DeviceAction](t, `{"seq": 1, "kind": "screenshot"}`)
	jsonEqual(t, "DeviceAction defaults", got, object{"seq": 1, "kind": "screenshot", "x": nil, "y": nil,
		"target": "", "text": "", "submit": false, "direction": nil, "key": nil})
	text := `{"seq": 1, "kind": "type", "text": "😀"}`
	jsonEqual(t, "a surrogate pair", dump[devicewire.DeviceAction](t, text)["text"], "😀")
}

// TestDeviceAnswerDefaultsAndSeqZero: seq 0 is the answer that the app started.
func TestDeviceAnswerDefaultsAndSeqZero(t *testing.T) {
	got := dump[devicewire.DeviceAnswer](t, `{"seq": 0, "ok": true}`)
	jsonEqual(t, "DeviceAnswer defaults", got, object{"seq": 0, "ok": true, "text": "", "image_b64": "",
		"media_type": "image/png", "width": 0, "height": 0, "error": "", "hint": ""})
	for _, raw := range []string{`{"seq": -1, "ok": true}`, `{"seq": 0}`, `{"ok": true}`,
		`{"seq": 0, "ok": true, "media_type": "image/gif"}`, `{"seq": 0, "ok": true, "width": 20001}`,
		`{"seq": 0, "ok": true, "height": -1}`} {
		if check[devicewire.DeviceAnswer](raw) == nil {
			t.Errorf("DeviceAnswer %s is accepted", raw)
		}
	}
	if err := check[devicewire.DeviceAnswer](`{"seq": 1, "ok": true, "media_type": "image/jpeg"}`); err != nil {
		t.Errorf("a JPEG is refused: %v", err)
	}
	text := strings.Repeat("😀", 50_000)
	if err := check[devicewire.DeviceAnswer](with(object{"seq": 1, "ok": true}, "text", text)); err != nil {
		t.Errorf("50000 code points are refused: %v", err)
	}
	if check[devicewire.DeviceAnswer](with(object{"seq": 1, "ok": true}, "text", text+"x")) == nil {
		t.Error("50001 code points are accepted")
	}
}

func TestDeviceOfferLimits(t *testing.T) {
	cases := []struct {
		field string
		value any
		ok    bool
	}{
		{"package", "com.example.shop", true}, {"package", "", true},
		{"package", "a." + strings.Repeat("b", 253), true}, {"package", "a." + strings.Repeat("b", 254), false},
		{"package", "shop", false}, {"package", "com.example.shop\n", false}, {"package", "1com.x", false},
		{"app", "", true}, {"app", strings.Repeat("a", 63), true}, {"app", strings.Repeat("a", 64), false},
		{"app", "-x", false}, {"app", "Shop", false},
		{"platform", "windows", true}, {"platform", "ios", false},
		{"project", strings.ToUpper(project), false}, {"project", project[:31], false},
		{"start_timeout_s", 7200, true}, {"start_timeout_s", 0, false}, {"start_timeout_s", 7200.5, false},
		{"max_s", 14400, true}, {"max_s", 0, false}, {"max_s", 14400.5, false},
		{"build_image", strings.Repeat("é", 400), true}, {"build_image", strings.Repeat("é", 401), false},
	}
	for _, c := range cases {
		if err := check[devicewire.DeviceOffer](with(offer, c.field, c.value)); (err == nil) != c.ok {
			t.Errorf("%s %.30v: error %v, want ok=%v", c.field, c.value, err, c.ok)
		}
	}
	got := dump[devicewire.DeviceOffer](t, with(offer))
	jsonEqual(t, "DeviceOffer defaults", got, object{"id": jobID, "platform": "android", "project": project,
		"app": "", "package": "", "build_image": "", "device_image": "", "start_timeout_s": 900, "max_s": 1800})
}

func TestPollAndNext(t *testing.T) {
	jsonEqual(t, "DevicePoll{}", dump[devicewire.DevicePoll](t, `{}`), object{"session": nil})
	if check[devicewire.DevicePoll](with(object{}, "session", object{"id": jobID, "platform": "android"})) == nil {
		t.Error("a session without project is accepted")
	}
	jsonEqual(t, "DeviceNext{}", dump[devicewire.DeviceNext](t, `{}`), object{"action": nil, "ended": false})
	if check[devicewire.DeviceNext](`{"action": {"seq": 1}}`) == nil {
		t.Error("an action without kind is accepted")
	}
	if err := check[devicewire.DeviceNext](with(object{"ended": true}, "action", action)); err != nil {
		t.Errorf("a next action is refused: %v", err)
	}
}
