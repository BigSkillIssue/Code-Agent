package hostworker

import (
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// maxPixels is the largest side of a screenshot an answer may name.
const maxPixels = 20_000

var (
	bounds     = regexp.MustCompile(`^\[([0-9]+),([0-9]+)\]\[([0-9]+),([0-9]+)\]$`)
	shellPlain = regexp.MustCompile(`^[A-Za-z0-9@%+=:,./_-]+$`)
)

// Element is one element of the screen, as uiautomator sees it. Everything in it is the app's own claim.
type Element struct {
	Kind       string // the last part of its class
	Text       string
	Name       string // content-desc, the accessibility name
	Ident      string // the last part of its resource-id
	X, Y, W, H int
	Clickable  bool
}

// Line is the element as a line for the agent.
func (e Element) Line() string {
	var label []string
	for _, part := range [][2]string{{"text", e.Text}, {"name", e.Name}, {"id", e.Ident}} {
		if part[1] != "" {
			label = append(label, part[0]+"="+pyRepr(part[1]))
		}
	}
	tap := ""
	if e.Clickable {
		tap = " tappable"
	}
	return fmt.Sprintf("%s %s (%d,%d,%d,%d)%s", e.Kind, strings.Join(label, " "), e.X, e.Y, e.W, e.H, tap)
}

// Center is where a tap on the element lands.
func (e Element) Center() (x, y int) {
	// A shift rounds down as Python's // does, also when the app claims a negative size.
	return e.X + e.W>>1, e.Y + e.H>>1
}

// Elements are the screen's elements with a text, a name, an id or a click handler, from uiautomator's XML;
// none when it is not whole.
func Elements(xmlText string) []Element {
	var found []Element
	decoder := xml.NewDecoder(strings.NewReader(xmlText))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return found
		}
		if err != nil {
			return nil
		}
		if node, ok := token.(xml.StartElement); ok && node.Name.Local == "node" {
			if e, ok := element(node.Attr); ok {
				found = append(found, e)
			}
		}
	}
}

// element is a node with something to say about it; false without one, or without plain bounds.
func element(attributes []xml.Attr) (Element, bool) {
	values := map[string]string{}
	for _, a := range attributes {
		values[a.Name.Local] = a.Value
	}
	match := bounds.FindStringSubmatch(values["bounds"])
	if match == nil {
		return Element{}, false
	}
	var at [4]int
	for i := range at {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return Element{}, false
		}
		at[i] = n
	}
	e := Element{Kind: afterLast(values["class"], "."), Text: values["text"], Name: values["content-desc"],
		Ident: afterLast(values["resource-id"], "/"), X: at[0], Y: at[1], W: at[2] - at[0], H: at[3] - at[1],
		Clickable: values["clickable"] == "true"}
	if e.Kind == "" {
		e.Kind = "View"
	}
	return e, e.Text != "" || e.Name != "" || e.Ident != "" || e.Clickable
}

// afterLast is what follows the last sep in s (all of s without one).
func afterLast(s, sep string) string { return s[strings.LastIndex(s, sep)+1:] }

// FindElement is the element a person would mean: the one with this text, name or id, else one whose text or
// name contains it; a tappable one first. An empty target means nothing (in Python it could tap anything).
func FindElement(items []Element, target string) (Element, bool) {
	wanted := foldCase(strings.TrimSpace(target))
	if wanted == "" {
		return Element{}, false
	}
	best, bestRank := Element{}, 0
	for _, e := range items {
		text, name := foldCase(e.Text), foldCase(e.Name)
		rank := 0
		switch {
		case wanted == text || wanted == name || wanted == foldCase(e.Ident):
			rank = 3
		case strings.Contains(text, wanted) || strings.Contains(name, wanted):
			rank = 1
		}
		if rank > 0 && e.Clickable {
			rank++
		}
		if rank > bestRank {
			best, bestRank = e, rank
		}
	}
	return best, bestRank > 0
}

// foldCase makes texts that differ only in case equal. The standard library has no str.casefold; this covers
// the simple foldings (upper, then lower case, so both forms of the Greek sigma meet) and the German ß.
func foldCase(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.ToUpper(s)), "ß", "ss")
}

// TypedText is the argument of the phone's `input text` for text: spaces as %s, as that command wants them, and
// the whole quoted for the phone's shell as one word (Python's shlex.quote).
func TypedText(text string) string {
	word := strings.ReplaceAll(strings.ReplaceAll(text, "%", `\%`), " ", "%s")
	if shellPlain.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
}

// PNGSize is a PNG's width and height from its header; 0, 0 when it is none, or larger than an answer may say.
func PNGSize(data []byte) (width, height int) {
	if len(data) < 24 || string(data[:8]) != "\x89PNG\r\n\x1a\n" || string(data[12:16]) != "IHDR" {
		return 0, 0
	}
	w, h := binary.BigEndian.Uint32(data[16:20]), binary.BigEndian.Uint32(data[20:24])
	if w > maxPixels || h > maxPixels {
		return 0, 0
	}
	return int(w), int(h)
}

// pyRepr is Python's repr of a string: what the agent reads stays on one line, with nothing invisible in it.
func pyRepr(s string) string {
	quote := '\''
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = '"'
	}
	var b strings.Builder
	b.WriteRune(quote)
	for _, c := range s {
		switch {
		case c == quote || c == '\\':
			b.WriteRune('\\')
			b.WriteRune(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case unicode.IsPrint(c):
			b.WriteRune(c)
		case c <= 0xff:
			fmt.Fprintf(&b, `\x%02x`, c)
		case c <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			fmt.Fprintf(&b, `\U%08x`, c)
		}
	}
	b.WriteRune(quote)
	return b.String()
}
