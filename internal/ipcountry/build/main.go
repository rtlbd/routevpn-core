// Command build writes internal/ipcountry/countries.bin.gz from the two CSV
// files of the npm package @ip-location-db/dbip-country (`make
// ip-countries` downloads and checks it):
//
//	go run ./internal/ipcountry/build VERSION IPV4_CSV IPV6_CSV OUT
//
// The same input always gives the same file.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"

	"github.com/rtlbd/routevpn-core/internal/ipcountry"
)

// minRanges refuses a list that is clearly not the whole one.
const minRanges = 100_000

func main() {
	if len(os.Args) != 5 {
		fmt.Fprintln(os.Stderr, "usage: build VERSION IPV4_CSV IPV6_CSV OUT")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3], os.Args[4]); err != nil {
		fmt.Fprintln(os.Stderr, "ip-countries:", err)
		os.Exit(1)
	}
}

func run(version, v4, v6, out string) error {
	if version == "" || len(version) > 64 {
		return errors.New("bad version")
	}
	var b bytes.Buffer
	b.WriteString(ipcountry.Magic)
	b.WriteByte(byte(len(version))) //nolint:gosec // G115: at most 64, checked above
	b.WriteString(version)
	for _, f := range []struct {
		path string
		bits int
	}{{v4, 32}, {v6, 64}} {
		rs, err := readFile(f.path, f.bits)
		if err != nil {
			return fmt.Errorf("%s: %w", f.path, err)
		}
		if len(rs) < minRanges {
			return fmt.Errorf("%s: only %d ranges", f.path, len(rs))
		}
		write(&b, rs)
		fmt.Printf("%s: %d ranges\n", f.path, len(rs))
	}
	var z bytes.Buffer
	zw, err := gzip.NewWriterLevel(&z, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := zw.Write(b.Bytes()); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(out, z.Bytes(), 0o644) //nolint:gosec // G306: a file of the repository, not a secret
}

type entry struct {
	start   uint64
	country string
}

func readFile(path string, bits int) ([]entry, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a build tool; the path is its argument
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return read(f, bits)
}

// read turns "first,last,CC" lines, sorted and without overlaps, into range
// starts. Addresses are cut to their upper bits; of several entries that
// begin inside one /64, the one that holds the /64's first address wins.
func read(in io.Reader, bits int) ([]entry, error) {
	var out []entry
	add := func(start uint64, country string) {
		if n := len(out); n > 0 && out[n-1].country == country {
			return
		}
		out = append(out, entry{start, country})
	}
	add(0, ipcountry.Unknown)
	var (
		prev netip.Addr // last address of the entry before
		c    = csv.NewReader(in)
	)
	c.FieldsPerRecord = 3
	for {
		rec, err := c.Read()
		if errors.Is(err, io.EOF) {
			if next := prev.Next(); next.IsValid() {
				if s, ok := firstUnitFrom(next); ok {
					set(&out, s, ipcountry.Unknown, add)
				}
			}
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		line, _ := c.FieldPos(0)
		first, err1 := netip.ParseAddr(rec[0])
		last, err2 := netip.ParseAddr(rec[1])
		if err1 != nil || err2 != nil || first.BitLen() != last.BitLen() || (first.BitLen() == 32) != (bits == 32) || last.Less(first) {
			return nil, fmt.Errorf("line %d: bad range", line)
		}
		if prev.IsValid() && !prev.Less(first) {
			return nil, fmt.Errorf("line %d: overlaps the line before", line)
		}
		cc := rec[2]
		if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
			return nil, fmt.Errorf("line %d: bad country", line)
		}
		if prev.IsValid() && prev.Next() != first {
			if s, ok := firstUnitFrom(prev.Next()); ok && s <= lastUnit(first) {
				set(&out, s, ipcountry.Unknown, add)
			}
		}
		if s, ok := firstUnitFrom(first); ok && s <= lastUnit(last) {
			set(&out, s, cc, add)
		}
		prev = last
	}
}

// set starts a range at start, replacing one that would be empty.
func set(out *[]entry, start uint64, country string, add func(uint64, string)) {
	if n := len(*out); n > 0 && (*out)[n-1].start == start {
		*out = (*out)[:n-1]
	}
	add(start, country)
}

// lastUnit is the unit (IPv4 address or IPv6 /64) a is in.
func lastUnit(a netip.Addr) uint64 {
	if a.Is4() {
		b := a.As4()
		return uint64(binary.BigEndian.Uint32(b[:]))
	}
	b := a.As16()
	return binary.BigEndian.Uint64(b[:8])
}

// firstUnitFrom is the first unit whose first address is a or later.
func firstUnitFrom(a netip.Addr) (uint64, bool) {
	u := lastUnit(a)
	if a.Is4() {
		return u, true
	}
	b := a.As16()
	if binary.BigEndian.Uint64(b[8:]) == 0 {
		return u, true
	}
	return u + 1, u+1 != 0
}

func write(b *bytes.Buffer, rs []entry) {
	b.Write(binary.AppendUvarint(nil, uint64(len(rs))))
	var at uint64
	for _, r := range rs {
		b.Write(binary.AppendUvarint(nil, r.start-at))
		at = r.start
	}
	for _, r := range rs {
		b.WriteString(r.country)
	}
}
