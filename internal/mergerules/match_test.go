package mergerules

import "testing"

func globs(t *testing.T, patterns []string, fold bool) Glob {
	t.Helper()
	g, err := Globs(patterns, fold)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGlobsMatchWholePathsFromTheRoot(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		yes, no []string
	}{
		{"migrations/**", []string{"migrations/0007.sql", "migrations/a/b.sql"}, []string{"migrations", "db/migrations/1.sql", "migrations2/a"}},
		// A path with neither * nor ? is the file and all that is under a directory of that name.
		{"migrations", []string{"migrations", "migrations/0007.sql", "migrations/a/b"}, []string{"migrations2", "db/migrations", "amigrations"}},
		{"db/schema.sql", []string{"db/schema.sql", "db/schema.sql/x"}, []string{"db/schema_sql", "x/db/schema.sql"}},
		{"migrations/", []string{"migrations/a", "migrations/a/b"}, []string{"migrations"}},
		{"/docs/**", []string{"docs/a.md"}, []string{"x/docs/a.md"}},
		{"  docs/**  ", []string{"docs/a.md"}, nil},
		// * and ? stay within one level; ** crosses levels.
		{"*.sql", []string{"a.sql"}, []string{"x/a.sql", "a.sqlx"}},
		{"docs/*.md", []string{"docs/a.md", "docs/.md"}, []string{"docs/x/a.md", "docs/a.md/b"}},
		{"**/*.sql", []string{"a.sql", "x/a.sql", "x/y/a.sql"}, []string{"a.sqlx"}},
		{"src/**/test_?.py", []string{"src/test_a.py", "src/x/y/test_b.py"}, []string{"src/test_ab.py", "src/test_.py", "src/x/test_/.py"}},
		{"a**b", []string{"ab", "a/x/b", "axb"}, []string{"a/x/c"}},
		{"**", []string{"a", "a/b"}, nil},
		// What a regular expression reads as a sign is a plain character here.
		{"a.b", []string{"a.b"}, []string{"axb"}},
		{"a+b/[x]/(y)|z", []string{"a+b/[x]/(y)|z"}, []string{"aab/x/y", "z"}},
		{"", nil, []string{"", "a"}},
		{"   ", nil, []string{"a"}},
	} {
		g := globs(t, []string{tc.pattern}, false)
		for _, p := range tc.yes {
			if !g.Match(p) {
				t.Errorf("%q does not match %q", tc.pattern, p)
			}
		}
		for _, p := range tc.no {
			if g.Match(p) {
				t.Errorf("%q matches %q", tc.pattern, p)
			}
		}
	}
}

func TestGlobsFoldCaseOnlyWhenAsked(t *testing.T) {
	for _, p := range []string{"Migrations/A.SQL", "MIGRATIONS/a.sql", "migrationſ/a.sql"} {
		if !globs(t, []string{"migrations/**"}, true).Match(p) {
			t.Errorf("with the case folded, migrations/** does not match %q", p)
		}
		if globs(t, []string{"migrations/**"}, false).Match(p) {
			t.Errorf("with the case kept, migrations/** matches %q", p)
		}
	}
	if !globs(t, []string{"Docs"}, true).Match("docs/a") || globs(t, []string{"Docs"}, false).Match("docs/a") {
		t.Error("a pattern without * or ? does not follow the case setting")
	}
}

func TestGlobsMatchWhenAnyPatternDoes(t *testing.T) {
	g := globs(t, []string{"docs/**", "*.md"}, false)
	for p, want := range map[string]bool{"docs/a": true, "README.md": true, "src/a.go": false} {
		if g.Match(p) != want {
			t.Errorf("Match(%q) = %v, want %v", p, !want, want)
		}
	}
	if globs(t, nil, false).Match("a") {
		t.Error("no pattern matches a path")
	}
}
