package main

import "testing"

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
