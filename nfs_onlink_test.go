//go:build unix

package nfs_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	nfs "github.com/willscott/go-nfs"
	nfsc "github.com/willscott/go-nfs-client/nfs"
	"github.com/willscott/go-nfs-client/nfs/rpc"
	"github.com/willscott/go-nfs-client/nfs/xdr"
	"github.com/willscott/go-nfs/helpers"
)

// A change implementation with Link but no support for special files.
type linkFS struct {
	billy.Filesystem
	billy.Change
}

func (f *linkFS) Link(oldname, newname string) error {
	return os.Link(filepath.Join(f.Root(), oldname), filepath.Join(f.Root(), newname))
}

func TestNFSv3Link(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "source"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	fs := &linkFS{Filesystem: osfs.New(dir)}
	h := helpers.NewCachingHandler(helpers.NewNullAuthHandler(fs), 16)
	client, err := rpc.DialTCP("tcp", startTestServer(t, h), false)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	m := nfsc.Mount{Client: client}
	target, err := m.Mount("/", rpc.AuthNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Unmount() }()
	_, source, err := target.Lookup("source")
	if err != nil {
		t.Fatal(err)
	}
	dst, err := target.Mkdir("dir", 0755)
	if err != nil {
		t.Fatal(err)
	}
	header := rpc.Header{Rpcvers: 2, Vers: nfsc.Nfs3Vers, Prog: nfsc.Nfs3Prog, Proc: uint32(nfs.NFSProcedureLink), Cred: rpc.AuthNull, Verf: rpc.AuthNull}
	info, err := target.FSInfo()
	if err != nil || info.Properties&nfs.FSInfoPropertyLink == 0 {
		t.Fatalf("FSINFO: %+v, %v", info, err)
	}
	conf := header
	conf.Proc = uint32(nfs.NFSProcedurePathConf)
	r, err := target.Call(&struct {
		rpc.Header
		Dir []byte
	}{conf, dst})
	if err != nil {
		t.Fatal(err)
	}
	var limits struct {
		Status uint32
		Attr   nfsc.PostOpAttr
		Max    uint32
	}
	if err := xdr.Read(r, &limits); err != nil || limits.Status != 0 || limits.Max <= 1 {
		t.Fatalf("PATHCONF: %+v, %v", limits, err)
	}
	link := func(name string, want nfs.NFSStatus) {
		t.Helper()
		r, err := target.Call(&struct {
			rpc.Header
			File, Dir []byte
			Name      string
		}{header, source, dst, name})
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Status nfs.NFSStatus
			File   nfsc.PostOpAttr
			Dir    nfsc.WccData
		}
		if err := xdr.Read(r, &reply); err != nil {
			t.Fatalf("LINK %q: %v (status %d)", name, err, reply.Status)
		}
		if reply.Status != want {
			t.Fatalf("LINK %q = %d, want %d", name, reply.Status, want)
		}
		if rest, err := io.ReadAll(r); err != nil || len(rest) != 0 {
			t.Fatalf("trailing LINK data: %x, %v", rest, err)
		}
		if want == nfs.NFSStatusOk && (!reply.File.IsSet || reply.File.Attr.Nlink != 2 || !reply.Dir.Before.IsSet || !reply.Dir.After.IsSet) {
			t.Fatalf("LINK result = %+v", reply)
		}
	}
	link("alias", nfs.NFSStatusOk)
	link("alias", nfs.NFSStatusExist)
	link("../x", nfs.NFSStatusInval)
	original, err := fs.Lstat("source")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := fs.Lstat("dir/alias")
	if err != nil || !os.SameFile(original, alias) {
		t.Fatalf("alias not linked: %v", err)
	}
}
