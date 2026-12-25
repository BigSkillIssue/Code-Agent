package hostworker_test

// android_device.py's pure parts (elements, find, typed) and screens.py's png_size: ports
// test_the_screen_reads_as_elements_and_taps_find_them, and pins Python's own answers for odd input.

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func TestTheScreenReadsAsElementsAndTapsFindThem(t *testing.T) {
	items := hostworker.Elements(phoneUI)
	var lines []string
	for _, item := range items {
		lines = append(lines, item.Line())
	}
	want := []string{"TextView text='Opening hours' (40,200,1000,60)",
		"Button text='Sign in' id='login' (100,2000,880,140) tappable",
		"ImageButton name='Open menu' (0,80,120,120) tappable"}
	if !slices.Equal(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
	found, ok := hostworker.FindElement(items, " sign in ")
	if x, y := found.Center(); !ok || x != 540 || y != 2070 {
		t.Errorf("sign in = %+v, %v; its centre %d,%d, want 540,2070", found, ok, x, y)
	}
	if found, ok := hostworker.FindElement(items, "menu"); !ok || found.Name != "Open menu" { // contains
		t.Errorf("menu = %+v, %v", found, ok)
	}
	for _, target := range []string{"checkout", "", "  "} { // Python taps any element for a blank target
		if found, ok := hostworker.FindElement(items, target); ok {
			t.Errorf("%q = %+v, want nothing", target, found)
		}
	}
	for text, want := range map[string][2]int{phoneScreen: {1080, 2400}, "no": {0, 0}, "": {0, 0}, phoneScreen[:23]: {0, 0},
		strings.Replace(phoneScreen, "IHDR", "IDAT", 1):                         {0, 0},
		strings.Replace(phoneScreen, "\x00\x00\x04\x38", "\xff\xff\xff\xff", 1): {0, 0}} { // no answer may carry it
		if w, h := hostworker.PNGSize([]byte(text)); [2]int{w, h} != want {
			t.Errorf("PNGSize(%q) = %d, %d, want %v", text, w, h, want)
		}
	}
}

func TestElementsOfOddScreens(t *testing.T) {
	node := func(attributes string) string { return `<h><node bounds="[1,2][3,4]" ` + attributes + `/></h>` }
	cases := map[string][]string{
		"<broken": nil,
		"":        nil,
		`<h><node text="a" bounds="[1,2][3,4]"/>`: nil, // cut off: nothing rather than a part
		node(``):                          nil, // nothing to say about it
		node(`clickable="true"`):          {"View  (1,2,2,2) tappable"},
		node(`text="it's"`):               {`View text="it's" (1,2,2,2)`}, // Python's repr
		node(`text="say &quot;hi&quot;"`): {`View text='say "hi"' (1,2,2,2)`},
		node(`text="it's &quot;x&quot;"`): {`View text='it\'s "x"' (1,2,2,2)`},
		node(`text="a&#10;b&#9;\"`):       {`View text='a\nb\t\\' (1,2,2,2)`},
		node("text=\"x\u200b\u00a0y\""):   {`View text='x\u200b\xa0y' (1,2,2,2)`},
		node(`text="ä😀"`):                 {`View text='ä😀' (1,2,2,2)`},
		`<h><node text="a"/></h>`:         nil,
		`<h><node text="a" bounds="0,0,1,1"/><node text="b" bounds="[0,0][1,1]"/></h>`:                        {"View text='b' (0,0,1,1)"},
		`<h><node text="a" bounds="[0,0][99999999999999999999,1]"/></h>`:                                      nil,
		`<!DOCTYPE h [<!ENTITY a SYSTEM "file:///etc/passwd">]><h><node text="&a;" bounds="[1,2][3,4]"/></h>`: nil,
	}
	for xml, want := range cases {
		var lines []string
		for _, item := range hostworker.Elements(xml) {
			lines = append(lines, item.Line())
		}
		if !slices.Equal(lines, want) {
			t.Errorf("%s = %q, want %q", xml, lines, want)
		}
	}
}

func TestFindElementPrefersTheExactThenTheTappable(t *testing.T) {
	items := []hostworker.Element{{Kind: "A", Text: "Save all"}, {Kind: "B", Text: "Save all now", Clickable: true},
		{Kind: "C", Text: "Save"}, {Kind: "D", Ident: "save", Clickable: true}, {Kind: "E", Name: "SAVE", Clickable: true},
		{Kind: "F", Text: "Straße"}, {Kind: "G", Ident: "only_the_id"}}
	for target, want := range map[string]string{"save": "D", "all": "B", "save all": "A", "STRASSE": "F", "only_the_id": "G",
		"only_the": ""} {
		if found, _ := hostworker.FindElement(items, target); found.Kind != want {
			t.Errorf("%q = %q, want %q", target, found.Kind, want)
		}
	}
}

// TestTypedTextIsOneWordForThePhonesShell: Python's shlex.quote, word for word; and what a shell makes of it.
func TestTypedTextIsOneWordForThePhonesShell(t *testing.T) {
	shell, noShell := exec.LookPath("sh")
	for text, want := range map[string]string{
		"it's 50% off":         `'it'"'"'s%s50\%%soff'`,
		"maria@lehm.de":        "maria@lehm.de",
		"a b":                  "a%sb",
		"":                     "''",
		"100%":                 `'100\%'`,
		"$(reboot)":            "'$(reboot)'",
		"`id`; rm -rf /":       "'`id`;%srm%s-rf%s/'",
		"a\nb":                 "'a\nb'",
		"-d 1":                 "-d%s1",
		"ä":                    "'ä'",
		`a&&b|c>d<e*?[]{}~#!\`: `'a&&b|c>d<e*?[]{}~#!\'`,
	} {
		got := hostworker.TypedText(text)
		if got != want {
			t.Errorf("TypedText(%q) = %s, want %s", text, got, want)
		}
		if noShell != nil {
			continue
		}
		out, err := exec.Command(shell, "-c", "printf '[%s]' "+got).Output()
		word := strings.ReplaceAll(strings.ReplaceAll(text, "%", `\%`), " ", "%s")
		if err != nil || string(out) != "["+word+"]" {
			t.Errorf("a shell reads %s as %q, %v; want one word %q", got, out, err, word)
		}
	}
}
