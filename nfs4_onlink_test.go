package nfs

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/willscott/go-nfs-client/nfs/xdr"
)

type nfs4LinkFS struct {
	billy.Filesystem
	billy.Change
}

func (f *nfs4LinkFS) Link(oldname, newname string) error {
	return os.Link(filepath.Join(f.Root(), oldname), filepath.Join(f.Root(), newname))
}

func TestLinkErrors(t *testing.T) {
	_, h, fs := newNFS4TestServer(t)
	ro := nfs4ReadOnlyFS{fs}
	if linkMax(h, fs) != 1 || linkMax(h, ro) != 1 {
		t.Fatal("advertised LINK without a writable Linker")
	}
	for _, tc := range []struct {
		source, target billy.Filesystem
		want           nfs4Status
	}{
		{fs, fs, nfs4ErrNotSupp}, {ro, ro, nfs4ErrROFS}, {fs, ro, nfs4ErrXDev},
	} {
		if got := nfs4StatusFromErr(link(h, tc.source, []string{"source"}, tc.target, []string{"target"})); got != tc.want {
			t.Errorf("LINK = %d, want %d", got, tc.want)
		}
	}
	for _, tc := range []struct {
		err error
		v3  NFSStatus
		v4  nfs4Status
	}{
		{syscall.EXDEV, NFSStatusXDev, nfs4ErrXDev}, {syscall.EMLINK, NFSStatusMlink, nfs4ErrMlink}, {syscall.EROFS, NFSStatusROFS, nfs4ErrROFS},
	} {
		err := linkError(&os.LinkError{Op: "link", Err: tc.err})
		if err.NFSStatus != tc.v3 || nfs4StatusFromErr(err) != tc.v4 {
			t.Errorf("%v: got %v, %d", tc.err, err, nfs4StatusFromErr(err))
		}
	}
}

func TestNFSv4Link(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	fs := &nfs4LinkFS{Filesystem: osfs.New(dir)}
	h := newNFSv4TestHandler(fs)
	srv := &Server{Handler: h}
	root := nfs4TestOp{nfs4OpPutRootFH, nil}
	lookup := nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{Name: "file"}}
	save := nfs4TestOp{nfs4OpSaveFH, nil}
	link := nfs4TestOp{nfs4OpLink, "alias"}
	attrs := nfs4TestOp{nfs4OpGetAttr, nfs4GetAttrArgs{Request: nfs4BitmapOf(nfs4AttrType, nfs4AttrLinkSupport, nfs4AttrMaxLink)}}
	status, r := nfs4RunCompound(t, srv, h, root, lookup, save, root, link, attrs)
	if status != nfs4OK {
		t.Fatalf("LINK status = %d", status)
	}
	for _, op := range []nfs4TestOp{root, lookup, save, root} {
		nfs4ExpectOp(t, r, op.op, nfs4OK, nil)
	}
	var change nfs4ChangeInfo
	nfs4ExpectOp(t, r, nfs4OpLink, nfs4OK, &change)
	var a nfs4FAttr
	nfs4ExpectOp(t, r, nfs4OpGetAttr, nfs4OK, &a)
	var vals struct {
		Type FileType
		Link bool
		Max  uint32
	}
	if err := xdr.Read(bytes.NewReader(a.Vals), &vals); err != nil {
		t.Fatal(err)
	}
	if vals.Type != FileTypeDirectory || !vals.Link || vals.Max <= 1 {
		t.Fatalf("target attributes = %+v", vals)
	}
	old, err := fs.Lstat("file")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := fs.Lstat("alias")
	if err != nil || !os.SameFile(old, alias) {
		t.Fatalf("alias not linked: %v", err)
	}
	for _, tc := range []struct {
		name string
		want nfs4Status
	}{
		{"alias", nfs4ErrExist}, {"..", nfs4ErrBadName}, {"x/y", nfs4ErrBadName}, {"", nfs4ErrInval}, {strings.Repeat("x", 256), nfs4ErrNameTooLong},
	} {
		if got, _ := nfs4RunCompound(t, srv, h, root, lookup, save, root, nfs4TestOp{nfs4OpLink, tc.name}); got != tc.want {
			t.Errorf("LINK %q = %d, want %d", tc.name, got, tc.want)
		}
	}
	if got, _ := nfs4RunCompound(t, srv, h, root, link); got != nfs4ErrNoFileHandle {
		t.Errorf("LINK without SAVEFH = %d", got)
	}
}
