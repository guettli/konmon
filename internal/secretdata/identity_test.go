package secretdata

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"
)

func TestLoadIdentities(t *testing.T) {
	dir := t.TempDir()
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	keyFile := []byte("# a comment\n" + id.String() + "\n")
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	encrypt := func(armored bool) []byte {
		r, err := age.NewScryptRecipient("correct horse")
		if err != nil {
			t.Fatal(err)
		}
		r.SetWorkFactor(10)
		var buf bytes.Buffer
		var out io.Writer = &buf
		aw := armor.NewWriter(&buf)
		if armored {
			out = aw
		}
		w, err := age.Encrypt(out, r)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(keyFile)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if armored {
			_ = aw.Close()
		}
		return buf.Bytes()
	}
	pass := func(p string) func() (string, error) { return func() (string, error) { return p, nil } }

	plain := write("plain", keyFile)
	ids, err := LoadIdentities(plain, nil)
	if err != nil || len(ids) != 1 {
		t.Fatalf("plain: %v %d", err, len(ids))
	}
	sealed, err := Seal(&Plain{UID: "u", ResourceVersion: "1", Data: map[string][]byte{"k": []byte("v")}},
		[]age.Recipient{id.Recipient()})
	if err != nil {
		t.Fatal(err)
	}
	for _, armored := range []bool{false, true} {
		p := write("enc", encrypt(armored))
		if _, err := LoadIdentities(p, nil); err == nil || !strings.Contains(err.Error(), "passphrase") {
			t.Errorf("armored %t, no terminal: %v", armored, err)
		}
		if _, err := LoadIdentities(p, pass("wrong")); err == nil || !strings.Contains(err.Error(), "wrong passphrase") {
			t.Errorf("armored %t, wrong: %v", armored, err)
		}
		ids, err := LoadIdentities(p, pass("correct horse"))
		if err != nil {
			t.Fatalf("armored %t: %v", armored, err)
		}
		if _, err := Open(sealed, "u", "1", ids); err != nil {
			t.Errorf("armored %t: open: %v", armored, err)
		}
	}
	if _, err := LoadIdentities(filepath.Join(dir, "enc"), func() (string, error) { return "", errors.New("no tty") }); err == nil ||
		err.Error() != "no tty" {
		t.Errorf("passphrase error: %v", err)
	}
	// A recipient or garbage: an error without the content.
	for _, content := range []string{id.Recipient().String() + "\n", "AGE-SECRET-KEY-PQ-1SECRETGARBAGE\n", ""} {
		_, err := LoadIdentities(write("bad", []byte(content)), nil)
		if err == nil || (content != "" && strings.Contains(err.Error(), strings.TrimSpace(content))) ||
			strings.Contains(err.Error(), "SECRETGARBAGE") {
			t.Errorf("%q: %v", content, err)
		}
	}
	if _, err := LoadIdentities(filepath.Join(dir, "missing"), nil); err == nil {
		t.Error("missing file")
	}
}
