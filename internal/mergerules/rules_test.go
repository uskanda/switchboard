package mergerules

import (
	"reflect"
	"testing"
)

func TestParseReadsEveryKey(t *testing.T) {
	r, err := Parse([]byte(`{"human_paths":["db/migrations/**"],"free_paths":["docs/**"],"max_lines":300,"max_files":0,"notes":["Sending a notification counts as critical."]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.HumanPaths, []string{"db/migrations/**"}) || !reflect.DeepEqual(r.FreePaths, []string{"docs/**"}) ||
		r.MaxLines == nil || *r.MaxLines != 300 || r.MaxFiles == nil || *r.MaxFiles != 0 || len(r.Notes) != 1 {
		t.Fatalf("Parse = %+v", r)
	}
}

func TestEveryKeyMayBeLeftOut(t *testing.T) {
	r, err := Parse([]byte("{}\n"))
	if err != nil || r.MaxLines != nil || r.MaxFiles != nil || r.HumanPaths != nil || r.Notes != nil {
		t.Fatalf("Parse({}) = %+v, %v", r, err)
	}
}

// Rules in another shape are an error, never rules with the odd part left out: a typo in a key must not loosen them.
func TestRulesInAnotherShapeAreRefused(t *testing.T) {
	for _, body := range []string{
		``, `not json`, `[]`, `null`, `"notes"`,
		`{"human_path":["db/**"]}`,     // an unknown key
		`{"max_lines":"300"}`,          // a number as a string
		`{"max_lines":-1}`,             // below zero
		`{"max_files":1.5}`,            // not a whole number
		`{"notes":"one string"}`,       // not a list
		`{"human_paths":[1]}`,          // not strings
		`{"notes":[]} {"notes":["x"]}`, // two values
		`{"notes":[]} trailing`,        // text after the object
	} {
		if r, err := Parse([]byte(body)); err == nil {
			t.Errorf("Parse(%s) = %+v, want an error", body, r)
		}
	}
}
