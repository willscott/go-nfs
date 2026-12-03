package nfs

import (
	"bytes"
	"encoding/binary"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5/util"
)

// allocatedBy reports the bytes f allocates.
func allocatedBy(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func TestNFSv4CompoundOpLimit(t *testing.T) {
	srv, handler, _ := newNFS4TestServer(t)
	ops := make([]nfs4TestOp, nfs4MaxOps+1)
	for i := range ops {
		ops[i] = nfs4TestOp{nfs4OpPutRootFH, nil}
	}
	status, resp := nfs4RunCompound(t, srv, handler, ops...)
	if status != nfs4ErrResource {
		t.Fatalf("compound status = %d, want NFS4ERR_RESOURCE", status)
	}
	for range nfs4MaxOps {
		nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
	}
	nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4ErrResource, nil)
}

func TestNFSv4CompoundReplyLimit(t *testing.T) {
	srv, handler, fs := newNFS4TestServer(t)
	if err := util.WriteFile(fs, "/big", make([]byte, MaxRead), 0644); err != nil {
		t.Fatal(err)
	}
	read := nfs4TestOp{nfs4OpRead, nfs4ReadArgs{StateID: nfs4AnonymousStateID, Count: MaxRead}}
	status, resp := nfs4RunCompound(t, srv, handler,
		nfs4TestOp{nfs4OpPutRootFH, nil},
		nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{Name: "big"}},
		read, read, read,
	)
	if status != nfs4ErrResource {
		t.Fatalf("compound status = %d, want NFS4ERR_RESOURCE", status)
	}
	nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
	nfs4ExpectOp(t, resp, nfs4OpLookup, nfs4OK, nil)
	var res nfs4ReadRes
	for range 2 {
		nfs4ExpectOp(t, resp, nfs4OpRead, nfs4OK, &res)
		if len(res.Data) != MaxRead {
			t.Fatalf("read %d bytes, want %d", len(res.Data), MaxRead)
		}
	}
	nfs4ExpectOp(t, resp, nfs4OpRead, nfs4ErrResource, nil)
}

func TestNFSv4ReadSizedByFile(t *testing.T) {
	srv, handler, fs := newNFS4TestServer(t)
	if err := util.WriteFile(fs, "/small", []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset uint64
		want   string
	}{{0, "hello"}, {3, "lo"}, {5, ""}, {1 << 40, ""}} {
		var status nfs4Status
		var resp io.Reader
		allocated := allocatedBy(func() {
			status, resp = nfs4RunCompound(t, srv, handler,
				nfs4TestOp{nfs4OpPutRootFH, nil},
				nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{Name: "small"}},
				nfs4TestOp{nfs4OpRead, nfs4ReadArgs{StateID: nfs4AnonymousStateID, Offset: tc.offset, Count: 0xffffffff}},
			)
		})
		if status != nfs4OK {
			t.Fatalf("offset %d: compound status = %d", tc.offset, status)
		}
		nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
		nfs4ExpectOp(t, resp, nfs4OpLookup, nfs4OK, nil)
		var res nfs4ReadRes
		nfs4ExpectOp(t, resp, nfs4OpRead, nfs4OK, &res)
		if string(res.Data) != tc.want || !res.EOF {
			t.Fatalf("offset %d: read %q eof=%v, want %q eof=true", tc.offset, res.Data, res.EOF, tc.want)
		}
		if allocated > 1<<20 {
			t.Fatalf("offset %d: a READ of a 5-byte file allocated %d bytes", tc.offset, allocated)
		}
	}
}

func TestNFSv4ArgsBoundedByRecord(t *testing.T) {
	// A PUTFH whose handle claims nfs4ArgLimit bytes in an 8-byte body.
	var data [8]byte
	binary.BigEndian.PutUint32(data[:], nfs4ArgLimit)
	var status nfs4Status
	allocated := allocatedBy(func() {
		var req nfs4PutFHArgs
		status = nfs4Decode(&io.LimitedReader{R: bytes.NewReader(data[:]), N: 8}, &req)
	})
	if status != nfs4ErrBadXDR {
		t.Fatalf("status = %d, want NFS4ERR_BADXDR", status)
	}
	if allocated >= nfs4ArgLimit {
		t.Fatalf("allocated %d bytes decoding an 8-byte body", allocated)
	}
}

func TestReadUpTo(t *testing.T) {
	content := strings.Repeat("0123456789", 1000) // 10000 bytes, spans several chunks
	for _, tc := range []struct {
		name     string
		off      uint64
		limit    uint64
		sizeHint int64
		want     string
		eof      bool
	}{
		{"exact size", 0, 1 << 20, 10000, content, true},
		{"limited", 0, 100, 10000, content[:100], false},
		{"offset", 9990, 1 << 20, 10000, content[9990:], true},
		{"past end", 20000, 1 << 20, 10000, "", true},
		{"offset overflow", 1 << 63, 1 << 20, 10000, "", true},
		// Virtual files such as /proc/cpuinfo report a size of zero.
		{"zero size hint", 0, 1 << 20, 0, content, true},
		{"zero size hint limited", 0, 6000, 0, content[:6000], false},
		{"zero size hint offset", 4000, 1 << 20, 0, content[4000:], true},
		// A size that understates the content still reads what the client
		// may take, and the hint marks EOF.
		{"stale small hint", 0, 1 << 20, 5, content[:5], true},
		{"zero limit", 0, 0, 10000, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, eof, err := readUpTo(strings.NewReader(content), tc.off, tc.limit, tc.sizeHint)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tc.want || eof != tc.eof {
				t.Fatalf("read %d bytes eof=%v, want %d bytes eof=%v", len(data), eof, len(tc.want), tc.eof)
			}
		})
	}
}

func TestReadUpToAllocation(t *testing.T) {
	r := bytes.NewReader([]byte("hello"))
	for _, hint := range []int64{0, 5} {
		allocated := allocatedBy(func() {
			if _, _, err := readUpTo(r, 0, MaxRead, hint); err != nil {
				t.Fatal(err)
			}
		})
		if allocated > 1<<16 {
			t.Fatalf("hint %d: reading 5 bytes with a %d-byte limit allocated %d bytes", hint, MaxRead, allocated)
		}
	}
}
