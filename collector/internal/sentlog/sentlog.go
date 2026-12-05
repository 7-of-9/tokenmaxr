// Package sentlog remembers what each event was like when it was queued for
// the server: per event, a 64-bit hash of its id and a 32-bit fingerprint of
// what goes on the wire. The weekly full reparse reads all history again,
// for what the cursors missed and for events that changed since (a better
// account attribution, a model learnt later); with this record it queues
// only those, not the whole history (owner report 2026-12-05: the app showed
// "Uploading 24% · 111,212 left" for a quarter of an hour, every week, while
// it sent the server what it already had). SPEC "Weekly re-check".
//
// The file is a list of 12-byte records (id hash, fingerprint; big-endian),
// appended as events are queued; a later record of an id replaces an earlier
// one. The re-check reads it whole and writes it back compacted.
package sentlog

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
)

const recLen = 12

// Rec is one queued event.
type Rec struct {
	Key   uint64
	Print uint32
}

// Set is the last fingerprint queued for each id hash.
type Set map[uint64]uint32

// Of is the record of event v (its wire form) with id id.
func Of(id string, v any) (Rec, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return Rec{}, false
	}
	k := fnv.New64a()
	k.Write([]byte(id))
	p := fnv.New32a()
	p.Write(b)
	return Rec{Key: k.Sum64(), Print: p.Sum32()}, true
}

// Has reports whether s holds r as it is: queued before, unchanged.
func (s Set) Has(r Rec) bool {
	p, ok := s[r.Key]
	return ok && p == r.Print
}

// Load reads the file at path. A missing file is ErrNotExist (no record yet:
// the caller cannot tell what the server has); a torn last record (a crash
// mid-append) is left out.
func Load(path string) (Set, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := Set{}
	r := bufio.NewReaderSize(f, 1<<16)
	var buf [recLen]byte
	for {
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return s, nil
			}
			return nil, err
		}
		s[binary.BigEndian.Uint64(buf[:8])] = binary.BigEndian.Uint32(buf[8:])
	}
}

func encode(recs []Rec) []byte {
	b := make([]byte, 0, len(recs)*recLen)
	for _, r := range recs {
		b = binary.BigEndian.AppendUint64(b, r.Key)
		b = binary.BigEndian.AppendUint32(b, r.Print)
	}
	return b
}

// Append adds recs to the file at path, creating it.
func Append(path string, recs []Rec) error {
	if len(recs) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(encode(recs)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Write replaces the file at path with s, one record per id.
func Write(path string, s Set) error {
	recs := make([]Rec, 0, len(s))
	for k, p := range s {
		recs = append(recs, Rec{k, p})
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(encode(recs)); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
