package main

import (
	"testing"
	"time"
)

func TestRelink(t *testing.T) {
	got := relink("[a](csr-pending.md), [b](../docs/usage.md#x), [c](https://x.org), [d](#fix)", "../../checks/")
	want := "[a](../../checks/csr-pending.md), [b](../../checks/../docs/usage.md#x), [c](https://x.org), [d](#fix)"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestCode(t *testing.T) {
	for in, want := range map[string]string{"a": "`a`", "a`b": "``a`b``", "`a": "`` `a ``"} {
		if got := code(in); got != want {
			t.Errorf("code(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDuration(t *testing.T) {
	for in, want := range map[time.Duration]string{
		15 * time.Minute: "15m", time.Hour: "1h", 90 * time.Second: "1m30s", 2*time.Hour + 30*time.Minute: "2h30m", 30 * time.Second: "30s",
	} {
		if got := duration(in); got != want {
			t.Errorf("duration(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestText(t *testing.T) {
	if got, want := text("prtb-owner-<name> *a_b* `c` a\\*b [x](y) &amp;"), `prtb-owner-\<name\> \*a\_b\* `+"\\`c\\`"+` a\\\*b \[x](y) \&amp;`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
