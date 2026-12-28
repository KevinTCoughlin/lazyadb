package groups

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// newFileHeader starts a groups file that lazyadb creates itself.
const newFileHeader = `# lazyadb device groups: lazyadb props -g NAME, lazyadb shell -g NAME CMD.
#
# [groups.NAME]
# description = "optional, shown by lazyadb groups"
# serials = ["SERIAL", ...]   # adb serials; ro.serialno for wifi devices
# match = ["manufacturer=samsung transport=usb", "model='Pixel 8*'"]
#
# A device is in the group if it is named in serials or matches any one
# match rule (all of a rule's KEY=VALUE terms must hold). Rule keys:
# transport (usb, wifi, emulator), model, manufacturer, serialno, or any
# property name with a dot. Values ignore case; a trailing * is a prefix.
`

// Edit returns data with group name's serials set to serials. A new group
// is appended as a [groups.NAME] table; an existing one has its serials
// line replaced (or one added under its header) only when replace is set.
// Nothing else in the file changes, comments included, and the result is
// parsed back and checked before it is returned: when an in-place edit
// cannot be made safely, Edit fails rather than rewriting the file.
func Edit(path string, data []byte, name string, serials []string, notes []string, replace bool) ([]byte, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("group name %q: use letters, digits, _ and -, at most 64", name)
	}
	if len(serials) == 0 {
		return nil, errors.New("no serials to save")
	}
	for _, s := range serials {
		if s == "" || strings.TrimSpace(s) != s || !utf8.ValidString(s) {
			return nil, fmt.Errorf("%q is not a serial", s)
		}
	}
	old, err := Parse(path, data)
	if err != nil {
		return nil, err
	}
	before, err := decode(path, data)
	if err != nil {
		return nil, err
	}
	want := expected(before, name, serials)

	nl := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		nl = "\r\n"
	}
	assignment := "serials = " + tomlList(serials)

	if _, exists := old.Groups[name]; !exists {
		if hasInlineGroups(strings.Split(string(data), "\n")) {
			return nil, fmt.Errorf("cannot append group %q to %s: its groups are an inline table, which TOML does not let a [groups.%s] table add to; add it by hand", name, path, name)
		}
		var b strings.Builder
		b.Write(data)
		if len(data) == 0 {
			b.WriteString(strings.ReplaceAll(newFileHeader, "\n", nl))
		} else if !bytes.HasSuffix(data, []byte("\n")) {
			b.WriteString(nl)
		}
		b.WriteString(nl + "[groups." + name + "]" + nl)
		for _, note := range notes {
			b.WriteString("# " + note + nl)
		}
		b.WriteString(assignment + nl)
		out := []byte(b.String())
		if err := check(path, out, want); err != nil {
			return nil, fmt.Errorf("cannot append group %q to %s safely (%v); add it by hand", name, path, err)
		}
		return out, nil
	}
	if !replace {
		return nil, fmt.Errorf("group %q already exists in %s: pass -replace to overwrite its serials", name, path)
	}

	lines := strings.SplitAfter(string(data), "\n")
	header := headerLine(strings.Split(string(data), "\n"), name)
	if header == 0 {
		return nil, fmt.Errorf("cannot find the [groups.%s] header in %s; edit the group by hand", name, path)
	}
	// The table runs to the next header. Its serials assignment starts on a
	// line of its own; the shortest run of lines from there whose
	// replacement parses back to exactly what is wanted is the whole value,
	// however the array was wrapped.
	end := len(lines)
	var st tomlState
	for i := header; i < len(lines); i++ {
		if !st.inValue() && strings.HasPrefix(strings.TrimSpace(lines[i]), "[") {
			end = i
			break
		}
		st.advance(lines[i])
	}
	var rep strings.Builder
	for _, note := range notes {
		rep.WriteString("# " + note + nl)
	}
	rep.WriteString(assignment + nl)
	replacement := rep.String()
	st = tomlState{}
	for i := header; i < end; i++ {
		if !st.inValue() && lineAssignsKey(lines[i], "serials") {
			// Our own notes about the old serials go with them.
			from := i
			for from > header && NoteRE.MatchString(strings.TrimRight(lines[from-1], "\r\n")) {
				from--
			}
			for j := i + 1; j <= end; j++ {
				out := splice(lines, from, j, replacement)
				if check(path, out, want) == nil {
					return out, nil
				}
			}
			return nil, fmt.Errorf("cannot rewrite the serials of group %q in %s safely; edit it by hand", name, path)
		}
		st.advance(lines[i])
	}
	// No serials yet (a rules-only or empty group): add the line under the
	// header. When the header is at EOF without a trailing newline, terminate
	// it first so the inserted line is not concatenated onto the header.
	insert := replacement
	if !strings.HasSuffix(lines[header-1], "\n") {
		insert = nl + insert
	}
	out := splice(lines, header, header, insert)
	if err := check(path, out, want); err != nil {
		return nil, fmt.Errorf("cannot add serials to group %q in %s safely (%v); edit it by hand", name, path, err)
	}
	return out, nil
}

// assignKey matches a key assignment at the start of a line, with the key
// bare or quoted.
var assignKey = regexp.MustCompile(`^[ \t]*(` + tomlKeyPattern + `)[ \t]*=`)

func lineAssignsKey(line, key string) bool {
	m := assignKey.FindStringSubmatch(line)
	return m != nil && unquoteKey(m[1]) == key
}

// hasInlineGroups reports whether lines define groups as a top-level inline
// table before any [table] header, ignoring lines inside multiline strings
// or open arrays.
func hasInlineGroups(lines []string) bool {
	var st tomlState
	for i, line := range lines {
		if i == 0 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if !st.inValue() {
			if strings.HasPrefix(strings.TrimSpace(line), "[") {
				return false
			}
			if lineAssignsKey(line, "groups") {
				return true
			}
		}
		st.advance(line)
	}
	return false
}

// NoteRE matches the comment SaveGroup writes above serials for a wifi
// device saved by its ro.serialno (see Note). The space is one in an mDNS
// name changed to avoid a clash, "adb-SERIAL-xyz (2)._adb-tls-connect._tcp".
var NoteRE = regexp.MustCompile(`^# \S+ was attached as \S+(?: \(\d+\)\._adb\S+)?$`)

// Note is the comment recording that serialno was attached as addr.
func Note(serialno, addr string) string { return serialno + " was attached as " + addr }

// tomlState tracks whether scanning TOML line by line is currently inside a
// multi-line string or an open array, so lines inside values that look like
// table headers or serials assignments are not mistaken for top-level entries.
type tomlState struct {
	multiline byte // '"' inside """...""", '\'' inside '''...''', or 0
	depth     int  // open '[' array nesting outside strings and comments
}

func (s *tomlState) inValue() bool { return s.multiline != 0 || s.depth > 0 }

func (s *tomlState) advance(line string) {
	inString := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case s.multiline != 0:
			if c == '\\' && s.multiline == '"' {
				i++
			} else if c == s.multiline && i+2 < len(line) && line[i+1] == c && line[i+2] == c {
				// TOML allows up to two literal quotes immediately before the
				// closing triple-quote delimiter (a run of 3, 4, or 5 quotes).
				for i < len(line) && line[i] == c {
					i++
				}
				i--
				s.multiline = 0
			}
		case inString != 0:
			if c == '\\' && inString == '"' {
				i++
			} else if c == inString {
				inString = 0
			}
		case c == '"' || c == '\'':
			if i+2 < len(line) && line[i+1] == c && line[i+2] == c {
				s.multiline = c
				i += 2
			} else {
				inString = c
			}
		case c == '#':
			return
		case c == '[':
			s.depth++
		case c == ']':
			if s.depth > 0 {
				s.depth--
			}
		}
	}
}

func splice(lines []string, from, to int, with string) []byte {
	var b strings.Builder
	for _, l := range lines[:from] {
		b.WriteString(l)
	}
	b.WriteString(with)
	for _, l := range lines[to:] {
		b.WriteString(l)
	}
	return []byte(b.String())
}

// expected is the decoded file once group name has these serials.
func expected(before map[string]any, name string, serials []string) map[string]any {
	want := deepCopy(before).(map[string]any)
	section, ok := want["groups"].(map[string]any)
	if !ok {
		section = map[string]any{}
		want["groups"] = section
	}
	table, ok := section[name].(map[string]any)
	if !ok {
		table = map[string]any{}
		section[name] = table
	}
	list := make([]any, len(serials))
	for i, s := range serials {
		list[i] = s
	}
	table["serials"] = list
	return want
}

func deepCopy(v any) any {
	switch v := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(v))
		for k, x := range v {
			m[k] = deepCopy(x)
		}
		return m
	case []any:
		s := make([]any, len(v))
		for i, x := range v {
			s[i] = deepCopy(x)
		}
		return s
	case []map[string]any:
		s := make([]map[string]any, len(v))
		for i, x := range v {
			s[i] = deepCopy(x).(map[string]any)
		}
		return s
	default:
		return v
	}
}

// check parses out and compares it with want, so an edit that would lose
// or change anything else is never written.
func check(path string, out []byte, want map[string]any) error {
	got, err := decode(path, out)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(got, want) {
		return errors.New("the edited file would read back differently")
	}
	_, err = Parse(path, out)
	return err
}

// tomlString quotes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < ' ' || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = tomlString(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// SaveGroup writes group name, with serials, to the groups file at path
// (see Edit). The file is replaced atomically, through a temporary file in
// its own directory, keeping its permissions; when path is a symlink, the
// file it points to is the one replaced, or created if it does not exist
// yet. A file that does not parse is never touched. notes become comment
// lines above the serials.
//
// Saves are serialized by a lock file beside the groups file (see lock), so
// two lazyadb processes saving at once each add their group rather than
// one silently replacing the other's.
func SaveGroup(path, name string, serials, notes []string, replace bool) error {
	target, err := resolveLink(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	unlock, err := lock(target)
	if err != nil {
		return err
	}
	defer unlock()

	data, err := os.ReadFile(target)
	mode := fs.FileMode(0o600)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		data = nil
	case err != nil:
		return fmt.Errorf("read groups file: %w", err)
	default:
		info, err := os.Stat(target)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	}

	out, err := Edit(path, data, name, serials, notes, replace)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".groups-*.toml")
	if err != nil {
		return err
	}
	// After a successful rename the temp file is gone and this fails by
	// design; it only matters on the error paths.
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Something that does not take the lock, such as an editor, may have
	// saved in the meantime; never overwrite that.
	now, err := os.ReadFile(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !bytes.Equal(now, data) {
		return fmt.Errorf("%s changed while saving; nothing was written, try again", path)
	}
	return os.Rename(tmp.Name(), target)
}

// maxLinks bounds how many symlinks resolveLink follows, as the kernel does.
const maxLinks = 40

// resolveLink is the file path names once symlinks are followed: the file
// to read and replace. A symlink whose target does not exist yet resolves
// to that target, so the first save creates the file the link points to
// rather than replacing the link with a file of its own.
func resolveLink(path string) (string, error) {
	target := path
	for range maxLinks {
		resolved, err := filepath.EvalSymlinks(target)
		if err == nil {
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		dest, err := os.Readlink(target)
		if err != nil {
			// Not a link: a file (or directory) that does not exist yet.
			return target, nil
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(target), dest)
		}
		target = dest
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", path)
}

// lockWait is how long a save waits for another one to finish.
const lockWait = 5 * time.Second

// lock takes the save lock for the groups file at target: target+".lock",
// which only one process at a time can create. A save holds it for a few
// milliseconds, so one that is still there after lockWait was most likely
// left by a process that died while saving, and is reported rather than
// taken over. The returned function releases the lock.
func lock(target string) (func(), error) {
	path := target + ".lock"
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		// Windows refuses to create a file another process is still
		// deleting with "access denied", so that is a busy lock too.
		busy := errors.Is(err, fs.ErrExist) || (runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission))
		if !busy {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another save to %s is still in progress after %s (lock file %s); if none is, delete the lock file and try again",
				target, lockWait, path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
