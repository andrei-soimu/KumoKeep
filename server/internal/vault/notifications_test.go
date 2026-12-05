package vault

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFrame(t *testing.T) {
	if got := hubPing; !bytes.Equal(got, []byte{0x02, 0x91, 0x06}) {
		t.Fatalf("ping: % x", got)
	}
	// 200 bytes of string: str8 header (2) + 200 = 202, a two-byte varint.
	f := frame(strings.Repeat("a", 200))
	if !bytes.Equal(f[:4], []byte{0xca, 0x01, 0xd9, 200}) || len(f) != 204 {
		t.Fatalf("long frame: % x", f[:4])
	}
	// The timestamp extension: nanoseconds above 34 bits of seconds.
	ts := msgpack(nil, time.Unix(1_700_000_000, 5))
	want := []byte{0xd7, 0xff, 0, 0, 0, 0x14, 0x65, 0x53, 0xf1, 0x00}
	if !bytes.Equal(ts, want) {
		t.Fatalf("timestamp: % x, want % x", ts, want)
	}
	if got := msgpack(nil, mp{{"A", -1}, {"B", 300}, {"C", nil}}); !bytes.Equal(got,
		[]byte{0x83, 0xa1, 'A', 0xff, 0xa1, 'B', 0xd3, 0, 0, 0, 0, 0, 0, 1, 0x2c, 0xa1, 'C', 0xc0}) {
		t.Fatalf("map: % x", got)
	}
}
