package mergerules

import (
	"fmt"
	"regexp"
	"strings"
)

// Glob is a set of the patterns of human_paths or free_paths.
type Glob []*regexp.Regexp

// Globs reads patterns. A pattern is matched against a whole path from the repository's root: ** crosses levels, *
// and ? stay within one. A pattern with neither is the file of that path and everything under a directory of that
// name, so that a rule written as "migrations" does not silently match nothing. A leading slash is dropped, and a
// trailing one means everything under the directory. fold matches without regard to case, as human_paths do: a file
// system that folds case reads "Migrations" as "migrations". A pattern that cannot be read is an error, and no
// pattern is then matched: a rule is never dropped in silence.
func Globs(patterns []string, fold bool) (Glob, error) {
	var g Glob
	for _, p := range patterns {
		p = strings.TrimPrefix(strings.TrimSpace(p), "/")
		if p == "" {
			continue // matches nothing
		}
		var b strings.Builder
		if fold {
			b.WriteString("(?i)")
		}
		b.WriteString(`\A`)
		switch {
		case strings.HasSuffix(p, "/"):
			p += "**"
			fallthrough
		case strings.ContainsAny(p, "*?"):
			for i := 0; i < len(p); {
				switch {
				case strings.HasPrefix(p[i:], "**/"):
					b.WriteString("(?:.*/)?")
					i += 3
				case strings.HasPrefix(p[i:], "**"):
					b.WriteString(".*")
					i += 2
				case p[i] == '*':
					b.WriteString("[^/]*")
					i++
				case p[i] == '?':
					b.WriteString("[^/]")
					i++
				default:
					// One character, which may be several bytes.
					n := 1
					for i+n < len(p) && p[i+n]&0xC0 == 0x80 {
						n++
					}
					b.WriteString(regexp.QuoteMeta(p[i : i+n]))
					i += n
				}
			}
		default:
			b.WriteString(regexp.QuoteMeta(p) + "(?:/.*)?")
		}
		b.WriteString(`\z`)
		re, err := regexp.Compile(b.String())
		if err != nil {
			return nil, fmt.Errorf("%s: the path %q cannot be read", Path, p)
		}
		g = append(g, re)
	}
	return g, nil
}

// Match reports whether path matches one of the patterns.
func (g Glob) Match(path string) bool {
	for _, re := range g {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}
