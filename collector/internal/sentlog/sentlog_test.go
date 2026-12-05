package sentlog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sent.bin")
	if _, err := Load(path); !os.IsNotExist(err) {
		t.Fatalf("missing file: %v", err)
	}
	type ev struct {
		ID  string `json:"id"`
		Out int    `json:"out"`
	}
	a, _ := Of("a", ev{"a", 1})
	b, _ := Of("b", ev{"b", 2})
	grown, _ := Of("a", ev{"a", 5})
	if a.Key == b.Key || a.Key != grown.Key || a.Print == grown.Print {
		t.Fatal("keys follow the id, prints the content")
	}
	if err := Append(path, []Rec{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := Append(path, []Rec{grown}); err != nil {
		t.Fatal(err)
	}
	// A crash mid-append leaves a torn record: it is left out.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.Write([]byte{1, 2, 3})
	f.Close()
	s, err := Load(path)
	if err != nil || len(s) != 2 || !s.Has(grown) || s.Has(a) || !s.Has(b) {
		t.Fatalf("loaded %v, %v", s, err)
	}
	if err := Write(path, s); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Size() != 2*recLen {
		t.Fatalf("compacted to %d bytes", fi.Size())
	}
	if again, _ := Load(path); len(again) != 2 || !again.Has(grown) {
		t.Fatalf("after write: %v", again)
	}
}
