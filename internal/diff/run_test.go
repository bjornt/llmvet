package diff

import (
	"bytes"
	"os"
	"reflect"
	"testing"

	"llmvet/internal/gittest"
)

func TestIsBinary(t *testing.T) {
	if IsBinary([]byte("hello, world\n")) || !IsBinary([]byte{0x00, 0x01, 0x02}) {
		t.Error("IsBinary disagrees with Git's NUL-in-the-first-8000-bytes rule")
	}
	// A NUL past the 8000th byte doesn't count.
	data := bytes.Repeat([]byte{'x'}, binaryCheckBytes+1)
	data[binaryCheckBytes] = 0
	if IsBinary(data) {
		t.Error("a NUL after the first 8000 bytes made the content binary")
	}
}

func TestRunIncludesBinaryUntrackedAsPlaceholder(t *testing.T) {
	r := gittest.New(t)
	r.Write("tracked.txt", "tracked\n")
	r.Commit("init", "tracked.txt")
	r.Write("text.txt", "hello\n")
	r.Write("binary.bin", "\x00\x01\x02\x03")

	origWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(r.Dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	d, err := Run(false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(d.Files) != 2 {
		t.Fatalf("got %d files, want 2", len(d.Files))
	}
	byPath := map[string]File{}
	for _, f := range d.Files {
		byPath[f.Path] = f
	}
	text, ok := byPath["text.txt"]
	if !ok {
		t.Fatal("text.txt missing from files")
	}
	if text.Status != StatusAdded || text.Binary || text.Kind != KindText || !text.Untracked || len(text.Hunks) != 1 {
		t.Errorf("text.txt = %+v; want an added, untracked text file with one hunk", text)
	}
	bin, ok := byPath["binary.bin"]
	if !ok {
		t.Fatal("binary.bin missing from files")
	}
	if bin.Status != StatusAdded || !bin.Binary || bin.Kind != KindBinary || len(bin.Hunks) != 0 {
		t.Errorf("binary.bin = %+v; want an added binary file with no hunks", bin)
	}
	wantUntracked := map[string]bool{"text.txt": true, "binary.bin": true}
	gotUntracked := map[string]bool{}
	for _, p := range d.Untracked {
		gotUntracked[p] = true
	}
	if !reflect.DeepEqual(gotUntracked, wantUntracked) {
		t.Errorf("untracked = %v, want %v", gotUntracked, wantUntracked)
	}
}
