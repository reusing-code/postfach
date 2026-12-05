package archive

import (
	"errors"
	"strings"
	"testing"
)

func TestFTSQuery(t *testing.T) {
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"foo bar", `"foo" "bar"`, true},
		{`"foo bar"`, `"foo bar"`, true},
		{"rechn*", `"rechn"*`, true},
		{`"`, "", false},
		{"*", "", false},
		{"(", "", false},
		{"-", "", false},
		{"   ", "", false},
		{"NEAR", `"NEAR"`, true},
		{"NEAR(a b)", `"NEAR(a" "b)"`, true},
		{"a OR b", `"a" "OR" "b"`, true},
		{"NOT x", `"NOT" "x"`, true},
		{`foo"bar`, `"foo" "bar"`, true},
		{`"unterminated phrase`, `"unterminated phrase"`, true},
		{"^x", `"^x"`, true},
		{"subject:x", `"subject:x"`, true},
		{"-x", `"-x"`, true},
		{`a*b*`, `"ab"*`, true},
		{"Müller", `"Müller"`, true},
		{"x AND", `"x" "AND"`, true},
		{"{col1 col2}: x", `"{col1" "col2}:" "x"`, true},
		{"\x00\x01", "", false},
	}
	for _, tt := range tests {
		got, ok, err := FTSQuery(tt.in)
		if err != nil || ok != tt.ok || got != tt.want {
			t.Errorf("FTSQuery(%q) = %q, %v, %v; want %q, %v", tt.in, got, ok, err, tt.want, tt.ok)
		}
	}
}

func TestFTSQueryLimits(t *testing.T) {
	if _, _, err := FTSQuery(strings.Repeat("a", MaxQueryBytes+1)); !errors.Is(err, ErrQueryTooLong) {
		t.Errorf("long input: %v", err)
	}
	got, ok, err := FTSQuery(strings.TrimSpace(strings.Repeat("w ", 40)))
	if err != nil || !ok || strings.Count(got, `"w"`) != MaxQueryTerms {
		t.Errorf("40 terms = %q", got)
	}
}
