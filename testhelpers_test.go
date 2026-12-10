package nfs_test

import (
	"io"
	"net"
	"testing"

	nfs "github.com/willscott/go-nfs"

	"github.com/willscott/go-nfs-client/nfs/xdr"
)

// readOpaque reads a variable-length opaque field and consumes the XDR
// 4-byte alignment padding. The go-nfs-client xdr.ReadOpaque helper does not
// consume the padding, which is fine for the last field of a body but breaks
// multi-field reads.
func readOpaque(r io.Reader) ([]byte, error) {
	length, err := xdr.ReadUint32(r)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	if pad := (4 - int(length)%4) % 4; pad > 0 {
		if _, err := io.CopyN(io.Discard, r, int64(pad)); err != nil {
			return nil, err
		}
	}
	return buf, nil
}

func startTestServer(t *testing.T, h nfs.Handler) string {
	t.Helper()
	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = nfs.Serve(listener, h) }()
	return listener.Addr().String()
}
