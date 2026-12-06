package export

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxDirBytes  = 100
	maxFileBytes = 150
)

// windowsReserved are device names Windows refuses as file names, also with
// an extension.
var windowsReserved = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// segment turns a name into one path element that unpacks on Linux, macOS
// and Windows: no separators, control or reserved characters, no trailing
// dots or spaces, no device names, never empty, "." or "..", at most max
// bytes.
func segment(name string, max int) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r) || r == utf8.RuneError:
			return -1
		case strings.ContainsRune(`<>:"/\|?*`, r):
			return '_'
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	name = truncate(name, max)
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return "_"
	}
	stem, _, _ := strings.Cut(name, ".")
	if windowsReserved[strings.ToLower(stem)] {
		name = "_" + name
	}
	return name
}

func truncate(s string, max int) string {
	for len(s) > max {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// dirSegment is one directory name. It never ends in ".eml", so it cannot
// collide with a message file.
func dirSegment(name string) string {
	s := segment(name, maxDirBytes)
	if strings.HasSuffix(strings.ToLower(s), ".eml") {
		s += "_"
	}
	return s
}

// dirSegments splits a folder on "/" into directory names; empty parts
// (the import root "/", "a//b") are dropped.
func dirSegments(folder string) []string {
	var out []string
	for part := range strings.SplitSeq(folder, "/") {
		if strings.TrimSpace(part) != "" {
			out = append(out, dirSegment(part))
		}
	}
	return out
}

// fileName is the name of a message file: the imported file's own name, or
// <date>_<id>.eml for IMAP messages.
func fileName(m Message) string {
	if m.first.FileName == "" {
		return fmt.Sprintf("%s_%d.eml", m.Date.UTC().Format("2006-01-02"), m.id)
	}
	name := m.first.FileName
	if !strings.HasSuffix(strings.ToLower(name), ".eml") {
		name += ".eml"
	}
	stem := segment(strings.TrimSuffix(name, name[len(name)-4:]), maxFileBytes-4)
	return stem + ".eml"
}

// names hands out paths that are unique ignoring case, so an archive
// unpacked on a case-insensitive file system loses nothing.
type names map[string]bool

func (n names) claim(p string) bool {
	key := strings.ToLower(p)
	if n[key] {
		return false
	}
	n[key] = true
	return true
}

// unique returns p, or p with a suffix before ext when p is taken.
func (n names) unique(p, ext, suffix string) string {
	if n.claim(p) {
		return p
	}
	base := strings.TrimSuffix(p, ext)
	for i := 1; ; i++ {
		candidate := base + "_" + suffix + ext
		if i > 1 {
			candidate = fmt.Sprintf("%s_%s_%d%s", base, suffix, i, ext)
		}
		if n.claim(candidate) {
			return candidate
		}
	}
}
