// Package groups reads and writes named device groups: saved sets of serials
// plus rules that pick devices by model, manufacturer, property, or
// transport. Groups live in a TOML file next to the known-devices store:
//
//	[groups.lab]
//	description = "the USB hub on my desk"
//	serials = ["R5CT30XXXXX", "ZY22XXXXXX"]
//
//	[groups.samsungs]
//	match = ["manufacturer=samsung"]
//
// A group is every device named in serials, plus every device that any one
// of its match rules picks (see Rule). lazyadb only ever appends to the file
// or rewrites one group's serials line, so comments and formatting stay.
package groups

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// FileName is the groups file's name inside the lazyadb config directory.
const FileName = "groups.toml"

// DefaultPath is where the groups file lives when none is configured: the
// user config directory ($XDG_CONFIG_HOME, or ~/.config, on Linux).
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lazyadb", FileName), nil
}

// Group is one named group from the file.
type Group struct {
	Name        string
	Description string
	// Serials are members by name: an adb serial, or a device's ro.serialno
	// for one attached over wifi, whose adb serial changes with its port.
	Serials []string
	// Rules pick further members; a device matching any one of them is in.
	Rules []Rule
	// Line is where the group is defined, 0 when it cannot be found.
	Line int
}

// Empty reports whether the group names no serials and has no rules.
func (g Group) Empty() bool { return len(g.Serials) == 0 && len(g.Rules) == 0 }

// Config is the parsed groups file.
type Config struct {
	Path string
	// Exists is false when there was no file to read.
	Exists bool
	Groups map[string]Group
}

// Names lists the groups in name order.
func (c *Config) Names() []string {
	names := make([]string, 0, len(c.Groups))
	for name := range c.Groups {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Lookup finds the named groups, failing on the first unknown name with a
// list of the names there are.
func (c *Config) Lookup(names []string) ([]Group, error) {
	out := make([]Group, 0, len(names))
	for _, name := range names {
		g, ok := c.Groups[name]
		if ok {
			out = append(out, g)
			continue
		}
		switch {
		case !c.Exists:
			return nil, fmt.Errorf("unknown group %q: there is no groups file at %s yet (create one with: lazyadb groups save NAME SERIAL...)", name, c.Path)
		case len(c.Groups) == 0:
			return nil, fmt.Errorf("unknown group %q: %s defines no groups", name, c.Path)
		default:
			return nil, fmt.Errorf("unknown group %q (groups in %s: %s)", name, c.Path, strings.Join(c.Names(), ", "))
		}
	}
	return out, nil
}

// Error is a problem with the groups file, at a line when it is known.
type Error struct {
	Path string
	Line int
	Msg  string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", e.Path, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.Path, e.Msg)
}

// Load reads the groups file at path. A missing file is an empty Config
// with Exists false; anything unreadable or malformed is an error naming
// the file and, where it can, the line.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{Path: path, Groups: map[string]Group{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read groups file: %w", err)
	}
	cfg, err := Parse(path, data)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// Parse reads groups file content. path is only used in errors.
func Parse(path string, data []byte) (*Config, error) {
	raw, err := decode(path, data)
	if err != nil {
		return nil, err
	}
	cfg := &Config{Path: path, Exists: true, Groups: map[string]Group{}}
	lines := strings.Split(string(data), "\n")
	fail := func(line int, format string, args ...any) error {
		return &Error{Path: path, Line: line, Msg: fmt.Sprintf(format, args...)}
	}

	for _, key := range sortedKeys(raw) {
		if key != "groups" {
			return nil, fail(findLine(lines, -1, key), "unknown key %q: the file holds [groups.NAME] tables", key)
		}
	}
	section, ok := raw["groups"]
	if !ok {
		return cfg, nil
	}
	tables, ok := section.(map[string]any)
	if !ok {
		return nil, fail(findLine(lines, -1, "groups"), "groups must be a table of [groups.NAME] tables")
	}
	for _, name := range sortedKeys(tables) {
		header := headerLine(lines, name)
		table, ok := tables[name].(map[string]any)
		if !ok {
			return nil, fail(findLine(lines, -1, name), "group %q must be a table, as in [groups.%s]", name, quoteKey(name))
		}
		if name == "" {
			return nil, fail(header, "a group needs a name")
		}
		g := Group{Name: name, Line: header}
		for _, key := range sortedKeys(table) {
			value := table[key]
			at := findLine(lines, header, key)
			switch key {
			case "description":
				s, ok := value.(string)
				if !ok {
					return nil, fail(at, "groups.%s.description must be a string", quoteKey(name))
				}
				g.Description = s
			case "serials":
				list, err := stringList(value)
				if err != nil {
					return nil, fail(at, "groups.%s.serials %v", quoteKey(name), err)
				}
				for _, s := range list {
					if strings.TrimSpace(s) != s || s == "" {
						return nil, fail(findLine(lines, header, s), "groups.%s.serials: %q is not a serial", quoteKey(name), s)
					}
				}
				g.Serials = list
			case "match":
				list, err := stringList(value)
				if err != nil {
					return nil, fail(at, "groups.%s.match %v", quoteKey(name), err)
				}
				for _, s := range list {
					rule, err := ParseRule(s)
					if err != nil {
						return nil, fail(findLine(lines, header, s), "groups.%s.match: rule %q: %v", quoteKey(name), s, err)
					}
					g.Rules = append(g.Rules, rule)
				}
			default:
				return nil, fail(at, "groups.%s: unknown key %q (want serials, match, or description)", quoteKey(name), key)
			}
		}
		cfg.Groups[name] = g
	}
	return cfg, nil
}

// decode parses the TOML itself, turning the parser's error (and, should it
// ever panic on hostile input, the panic) into an Error with a line.
func decode(path string, data []byte) (raw map[string]any, err error) {
	defer func() {
		if r := recover(); r != nil {
			raw, err = nil, &Error{Path: path, Msg: fmt.Sprintf("not valid TOML: %v", r)}
		}
	}()
	raw = map[string]any{}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		var perr toml.ParseError
		if errors.As(err, &perr) {
			return nil, &Error{Path: path, Line: lineAt(data, perr.Position), Msg: "not valid TOML: " + perr.Message}
		}
		return nil, &Error{Path: path, Msg: "not valid TOML: " + err.Error()}
	}
	return raw, nil
}

// lineAt is the line the parser's error is on. The parser counts the
// newline that ends a line as the start of the next, and puts errors at
// the end of the file past any trailing blank lines; both are moved back
// onto the line the problem is on.
func lineAt(data []byte, pos toml.Position) int {
	off := pos.Start
	if off < 0 || off > len(data) {
		return pos.Line
	}
	if off == len(data) {
		off = len(bytes.TrimRight(data, " \t\r\n"))
		if off > 0 {
			off--
		}
	}
	return 1 + bytes.Count(data[:off], []byte("\n"))
}

func stringList(value any) ([]string, error) {
	items, ok := value.([]any)
	if !ok {
		if s, isString := value.(string); isString {
			return nil, fmt.Errorf("must be a list: write [%q]", s)
		}
		return nil, errors.New("must be a list of strings")
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, errors.New("must be a list of strings")
		}
		list = append(list, s)
	}
	return list, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// bareKey matches the names TOML takes unquoted, and the only names
// SaveGroup will write.
var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidName reports whether name can be saved as a group: letters, digits,
// _ and -, at most 64 of them.
func ValidName(name string) bool { return len(name) <= 64 && bareKey.MatchString(name) }

func quoteKey(name string) string {
	if bareKey.MatchString(name) {
		return name
	}
	return tomlString(name)
}

// tomlKeyPattern matches one bare, basic-quoted, or literal-quoted TOML key.
const tomlKeyPattern = `"(?:[^"\\]|\\.)*"|'[^']*'|[A-Za-z0-9_-]+`

// headerRE matches a [groups.NAME] table header, with either key bare or quoted.
var headerRE = regexp.MustCompile(`^\s*\[\s*(` + tomlKeyPattern + `)\s*\.\s*(` + tomlKeyPattern + `)\s*\]\s*(?:#.*)?$`)

// headerLine is the 1-based line of the [groups.NAME] header, or 0.
func headerLine(lines []string, name string) int {
	var st tomlState
	for i, line := range lines {
		if i == 0 {
			// A byte order mark, which some Windows editors write, is not
			// part of the first line's text.
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if !st.inValue() {
			m := headerRE.FindStringSubmatch(strings.TrimRight(line, "\r"))
			if m != nil && unquoteKey(m[1]) == "groups" && unquoteKey(m[2]) == name {
				return i + 1
			}
		}
		st.advance(line)
	}
	return 0
}

func unquoteKey(key string) string {
	if len(key) >= 2 && (key[0] == '"' || key[0] == '\'') {
		var v struct{ K string }
		if _, err := toml.Decode("K = "+key, &v); err == nil {
			return v.K
		}
	}
	return key
}

// findLine is a best-effort guess at the line of an error about text: the
// first line from line after (1-based; <= 0 for the whole file) that
// mentions it, else the first anywhere, else after itself, else 0.
func findLine(lines []string, after int, text string) int {
	if text == "" {
		return max(after, 0)
	}
	for i := max(after-1, 0); i < len(lines); i++ {
		if strings.Contains(lines[i], text) {
			return i + 1
		}
	}
	for i := range lines {
		if strings.Contains(lines[i], text) {
			return i + 1
		}
	}
	return max(after, 0)
}
