package telnyx

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// Removed replaces the characters of every value RedactMedia takes out.
const Removed = "[removed]"

// mediaKeys are the keys whose values hold Telnyx media addresses: media[] on a
// message, in Telnyx's answer to POST /v2/messages and in every message webhook,
// and media_urls, the share links a send carries.
var mediaKeys = map[string]bool{"media": true, "media_urls": true}

// errorWords mark keys whose values are Telnyx's words about a failure, where
// Telnyx can repeat a share link it couldn't fetch.
var errorWords = []string{"error", "detail", "title"}

// textPaths are the message text fields: the words a person typed, in a message
// webhook (data.payload.text) and in Telnyx's answer to a send (data.text). An
// address with a query string there is the person's own link, such as a maps
// link, not a carrier media address, so it stays; a share link there still
// takes the whole value.
var textPaths = map[string]bool{"data.payload.text": true, "data.text": true}

// shareLinkPath is the path every CORE-44 file share link carries
// (https://<firm host>/share/f/<token>). Its token is in the path, so the link
// has no query string.
const shareLinkPath = "/share/f/"

// webAddress is any address with a scheme, such as https://, s3:// or ftp://.
var webAddress = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://\S+`)

// maxRedactDepth caps how deep RedactMedia walks; a body nested deeper is one it
// can't read.
var maxRedactDepth = thousand

var (
	errRedactNotJSON  = errors.New("the body isn't JSON")
	errRedactTooDeep  = errors.New("the body is nested too deep to read")
	errRedactBadValue = errors.New("the body holds a string the module can't read")
)

// RedactMedia makes Telnyx's bytes safe for a carrier record (sms.provider.v1,
// Carrier records). It returns raw with the characters of every media address,
// share link and signed URL replaced by [removed] in place, every other byte as
// received, and the JSON path of each value it replaced, in dot and index form
// (data.payload.media[0].url), in the order they appear. paths is empty, never
// nil, when nothing was removed. A string value is removed when:
//   - it holds one of shareLinks, the CORE-44 links the module was given for the send;
//   - it sits under a media or media_urls key and holds an address, or sits at a
//     key with "url" in its name there and isn't blank;
//   - it sits under a key about an error (error, errors, detail, title) and holds
//     an address, since Telnyx repeats a link it couldn't fetch there and a status
//     webhook comes after the module has let go of the send's links;
//   - it holds a CORE-44 share link, any address whose path holds /share/f/,
//     anywhere in the body, whether or not the module was given the send's links
//     (a webhook never is), and in the message text field too;
//   - it holds an address with a query string anywhere but the message text field
//     (data.payload.text, data.text), which is how a signed URL carries its
//     signature. In the message text field an address with a query string is
//     the person's own link and stays.
//
// The checks read each value decoded, so an escaped address (https:\/\/...)
// counts the same as a plain one.
//
// An error means the body can't be read as JSON, so its media addresses can't be
// found and the caller makes no record.
func RedactMedia(raw []byte, shareLinks []string) ([]byte, []string, error) {
	if !json.Valid(raw) {
		return nil, nil, errRedactNotJSON
	}
	w := &redactWalker{b: raw}
	for _, link := range shareLinks {
		if link = strings.TrimSpace(link); link != "" {
			w.links = append(w.links, link)
		}
	}
	w.space()
	if err := w.value("", redactContext{}, zero); err != nil {
		return nil, nil, err
	}
	out := make([]byte, zero, len(raw))
	paths := make([]string, zero, len(w.hits))
	last := zero
	for _, h := range w.hits {
		out = append(out, raw[last:h.start]...)
		out = append(out, strconv.Quote(Removed)...)
		last = h.end
		paths = append(paths, h.path)
	}
	out = append(out, raw[last:]...)
	return out, paths, nil
}

// redactContext is where a value sits: the nearest key above it, and whether a
// media key or an error key is above it.
type redactContext struct {
	key   string
	media bool
	error bool
}

func (c redactContext) under(key string) redactContext {
	lower := strings.ToLower(key)
	next := redactContext{key: lower, media: c.media || mediaKeys[lower], error: c.error}
	for _, word := range errorWords {
		if strings.Contains(lower, word) {
			next.error = true
		}
	}
	return next
}

// redactHit is one string value to replace: its path and its bytes, quotes included.
type redactHit struct {
	path       string
	start, end int
}

// redactWalker reads a body json.Valid has passed, keeping each string value's
// byte range so it can be replaced without touching any other byte.
type redactWalker struct {
	b     []byte
	i     int
	links []string
	hits  []redactHit
}

func (w *redactWalker) space() {
	for w.i < len(w.b) && strings.IndexByte(" \t\r\n", w.b[w.i]) >= zero {
		w.i++
	}
}

func (w *redactWalker) value(path string, c redactContext, depth int) error {
	if depth > maxRedactDepth {
		return errRedactTooDeep
	}
	switch w.b[w.i] {
	case '{':
		w.i++
		w.space()
		if w.b[w.i] == '}' {
			w.i++
			return nil
		}
		for {
			w.space()
			key, err := w.str()
			if err != nil {
				return err
			}
			w.space()
			w.i++ // the colon
			w.space()
			child := key
			if path != "" {
				child = path + "." + key
			}
			if err := w.value(child, c.under(key), depth+one); err != nil {
				return err
			}
			w.space()
			if w.b[w.i] == ',' {
				w.i++
				continue
			}
			w.i++ // the closing brace
			return nil
		}
	case '[':
		w.i++
		w.space()
		if w.b[w.i] == ']' {
			w.i++
			return nil
		}
		for n := zero; ; n++ {
			w.space()
			if err := w.value(path+"["+strconv.Itoa(n)+"]", c, depth+one); err != nil {
				return err
			}
			w.space()
			if w.b[w.i] == ',' {
				w.i++
				continue
			}
			w.i++ // the closing bracket
			return nil
		}
	case '"':
		start := w.i
		text, err := w.str()
		if err != nil {
			return err
		}
		if w.removes(text, path, c) {
			w.hits = append(w.hits, redactHit{path: path, start: start, end: w.i})
		}
	default:
		for w.i < len(w.b) && strings.IndexByte(",]} \t\r\n", w.b[w.i]) < zero {
			w.i++
		}
	}
	return nil
}

// str reads the string at w.i and returns its decoded text.
func (w *redactWalker) str() (string, error) {
	start := w.i
	w.i++
	for w.i < len(w.b) && w.b[w.i] != '"' {
		if w.b[w.i] == '\\' {
			w.i++
		}
		w.i++
	}
	w.i++
	var text string
	if w.i > len(w.b) || json.Unmarshal(w.b[start:w.i], &text) != nil {
		return "", errRedactBadValue
	}
	return text, nil
}

func (w *redactWalker) removes(text, path string, c redactContext) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, link := range w.links {
		if strings.Contains(text, link) {
			return true
		}
	}
	if holdsShareLink(text) {
		return true
	}
	if c.media && strings.Contains(c.key, "url") {
		return true
	}
	addresses := webAddress.FindAllString(text, -one)
	if len(addresses) > zero && (c.media || c.error) {
		return true
	}
	if textPaths[path] {
		return false
	}
	for _, a := range addresses {
		if strings.Contains(a, "?") {
			return true
		}
	}
	return false
}

// holdsShareLink reports whether text holds a CORE-44 share link: /share/f/ in
// the text as written or with its escaped slashes (%2F) decoded, so a link passed
// on inside another address (?url=https%3A%2F%2F...%2Fshare%2Ff%2F...) counts too.
func holdsShareLink(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, shareLinkPath) || strings.Contains(strings.ReplaceAll(lower, "%2f", "/"), shareLinkPath)
}
