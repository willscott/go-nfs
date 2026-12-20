package nfs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
)

// osModeFS is a file system on a real directory, where the operating system
// enforces file modes, with the Change operations the server uses.
type osModeFS struct {
	billy.Filesystem
	dir string
}

func (p osModeFS) Chmod(name string, mode os.FileMode) error {
	return os.Chmod(filepath.Join(p.dir, name), mode)
}
func (osModeFS) Lchown(string, int, int) error { return nil }
func (osModeFS) Chown(string, int, int) error  { return nil }
func (p osModeFS) Chtimes(name string, atime, mtime time.Time) error {
	return os.Chtimes(filepath.Join(p.dir, name), atime, mtime)
}

// skipUnlessModesEnforced skips a test that needs the operating system to
// refuse access to a read-only file, which root, and Windows, do not.
func skipUnlessModesEnforced(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file modes are not enforced for this user or platform")
	}
}

func newOSModeServer(t *testing.T) (*Server, Handler, string) {
	t.Helper()
	dir := t.TempDir()
	handler := newNFSv4TestHandler(osModeFS{osfs.New(dir), dir})
	return &Server{Handler: handler, ID: [8]byte{1}}, handler, dir
}

func nfs4OpenCreate0644(client uint64) nfs4TestOp {
	return nfs4OpenFile(client, "f", "o", &nfs4CreateHow{Mode: nfs4CreateUnchecked})
}

func nfs4WriteTo(t *testing.T, srv *Server, handler Handler, name string, id nfs4StateID, data string) nfs4Status {
	t.Helper()
	status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
		nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{name}},
		nfs4TestOp{nfs4OpWrite, nfs4WriteArgs{StateID: id, Data: []byte(data)}})
	return status
}

// A client creates a file with OPEN, makes it read-only, and writes it through
// the open, as git does for every object file. It is the permission at OPEN,
// not at each WRITE, that counts, as with open(2) on a local disk.
func TestNFSv4WriteThroughOpenAfterChmodReadOnly(t *testing.T) {
	skipUnlessModesEnforced(t)
	srv, handler, dir := newOSModeServer(t)
	client := nfs4TestCompoundClient(t, srv, handler, "c")

	status, resp := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil}, nfs4OpenCreate0644(client))
	if status != nfs4OK {
		t.Fatalf("OPEN: status = %d", status)
	}
	nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
	var opened nfs4OpenRes
	nfs4ExpectOp(t, resp, nfs4OpOpen, nfs4OK, &opened)

	if err := os.Chmod(filepath.Join(dir, "f"), 0444); err != nil {
		t.Fatal(err)
	}
	if status := nfs4WriteTo(t, srv, handler, "f", opened.StateID, "data"); status != nfs4OK {
		t.Fatalf("WRITE through the open of a file made read-only: status = %d", status)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "f")); err != nil || string(got) != "data" {
		t.Fatalf("content %q, %v", got, err)
	}
}

// Without an open, a read-only file is not writable: the descriptor belongs to
// the open that made it.
func TestNFSv4WriteWithoutOpenIsRefusedOnReadOnlyFile(t *testing.T) {
	skipUnlessModesEnforced(t)
	srv, handler, dir := newOSModeServer(t)
	if err := os.WriteFile(filepath.Join(dir, "f"), nil, 0444); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]nfs4StateID{"anonymous": nfs4AnonymousStateID, "bypass": nfs4BypassStateID} {
		if status := nfs4WriteTo(t, srv, handler, "f", id, "x"); status != nfs4ErrAccess {
			t.Errorf("%s stateid: status = %d, want NFS4ERR_ACCESS", name, status)
		}
	}
}

// Opening an existing read-only file for writing is refused at OPEN.
func TestNFSv4OpenForWritingReadOnlyFileIsRefused(t *testing.T) {
	skipUnlessModesEnforced(t)
	srv, handler, dir := newOSModeServer(t)
	if err := os.WriteFile(filepath.Join(dir, "f"), nil, 0444); err != nil {
		t.Fatal(err)
	}
	client := nfs4TestCompoundClient(t, srv, handler, "c")
	status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil}, nfs4OpenFile(client, "f", "o", nil))
	if status != nfs4ErrAccess {
		t.Fatalf("OPEN: status = %d, want NFS4ERR_ACCESS", status)
	}
}

func nfs4OpenCreated(t *testing.T, srv *Server, handler Handler, client uint64) nfs4OpenRes {
	t.Helper()
	status, resp := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil}, nfs4OpenCreate0644(client))
	if status != nfs4OK {
		t.Fatalf("OPEN: status = %d", status)
	}
	nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
	var opened nfs4OpenRes
	nfs4ExpectOp(t, resp, nfs4OpOpen, nfs4OK, &opened)
	return opened
}

// released checks that the descriptor an open kept no longer writes.
func released(t *testing.T, held *nfs4HeldFile) {
	t.Helper()
	if held == nil {
		t.Fatal("OPEN for writing kept no descriptor")
	}
	if _, err := held.writeAt([]byte("x"), 0); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("write through a released descriptor: err = %v, want os.ErrClosed", err)
	}
}

// The descriptor is kept as long as the open: it is released by CLOSE, by the
// lease of the client running out, and when the open is downgraded to read.
func TestNFSv4HeldDescriptorIsReleased(t *testing.T) {
	t.Run("close", func(t *testing.T) {
		srv, handler, _ := newOSModeServer(t)
		opened := nfs4OpenCreated(t, srv, handler, nfs4TestCompoundClient(t, srv, handler, "c"))
		held := srv.nfs4State().heldFile(opened.StateID)
		status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
			nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
			nfs4TestOp{nfs4OpClose, nfs4CloseArgs{StateID: opened.StateID}})
		if status != nfs4OK {
			t.Fatalf("CLOSE: status = %d", status)
		}
		released(t, held)
		// A WRITE with the stateid of the closed open is refused.
		if status := nfs4WriteTo(t, srv, handler, "f", opened.StateID, "x"); status != nfs4ErrBadStateID && status != nfs4ErrOldStateID {
			t.Fatalf("WRITE after CLOSE: status = %d, want a stateid error", status)
		}
	})

	t.Run("lease", func(t *testing.T) {
		srv, handler, _ := newOSModeServer(t)
		opened := nfs4OpenCreated(t, srv, handler, nfs4TestCompoundClient(t, srv, handler, "c"))
		held := srv.nfs4State().heldFile(opened.StateID)
		sm := srv.nfs4State()
		later := time.Now().Add(nfs4LeaseGrace + time.Second)
		sm.now = func() time.Time { return later }
		sm.mu.Lock()
		sm.lastSweep = time.Time{}
		sm.sweepLocked()
		sm.mu.Unlock()
		released(t, held)
	})

	t.Run("downgrade", func(t *testing.T) {
		srv, handler, _ := newOSModeServer(t)
		opened := nfs4OpenCreated(t, srv, handler, nfs4TestCompoundClient(t, srv, handler, "c"))
		held := srv.nfs4State().heldFile(opened.StateID)
		status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
			nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
			nfs4TestOp{nfs4OpOpenDowngrade, nfs4OpenDowngradeArgs{StateID: opened.StateID, Seqid: 2, ShareAccess: nfs4ShareAccessRead}})
		if status != nfs4OK {
			t.Fatalf("OPEN_DOWNGRADE: status = %d", status)
		}
		released(t, held)
	})
}

// A client that opens a file it has open already (the same owner shares one
// open state) keeps writing through the first descriptor, and one CLOSE
// releases it.
func TestNFSv4ReopenSharesTheDescriptor(t *testing.T) {
	srv, handler, dir := newOSModeServer(t)
	client := nfs4TestCompoundClient(t, srv, handler, "c")
	first := nfs4OpenCreated(t, srv, handler, client)
	held := srv.nfs4State().heldFile(first.StateID)

	status, resp := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil}, nfs4OpenFile(client, "f", "o", nil))
	if status != nfs4OK {
		t.Fatalf("second OPEN: status = %d", status)
	}
	nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
	var second nfs4OpenRes
	nfs4ExpectOp(t, resp, nfs4OpOpen, nfs4OK, &second)
	if srv.nfs4State().heldFile(second.StateID) != held {
		t.Fatal("the second OPEN replaced the descriptor")
	}
	if status := nfs4WriteTo(t, srv, handler, "f", second.StateID, "data"); status != nfs4OK {
		t.Fatalf("WRITE: status = %d", status)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "f")); string(got) != "data" {
		t.Fatalf("content %q", got)
	}
	status, _ = nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
		nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
		nfs4TestOp{nfs4OpClose, nfs4CloseArgs{StateID: second.StateID}})
	if status != nfs4OK {
		t.Fatalf("CLOSE: status = %d", status)
	}
	released(t, held)
}

// A lock stateid writes through the open it was taken under.
func TestNFSv4WriteWithLockStateID(t *testing.T) {
	srv, handler, dir := newOSModeServer(t)
	client := nfs4TestCompoundClient(t, srv, handler, "c")
	opened := nfs4OpenCreated(t, srv, handler, client)
	status, resp := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
		nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
		nfs4TestOp{nfs4OpLock, nfs4LockArgs{LockType: nfs4WriteLT, Length: 100, Locker: nfs4Locker{
			NewLockOwner: true,
			OpenOwner:    nfs4OpenToLockOwner{OpenStateID: opened.StateID, LockOwner: nfs4Owner{ClientID: client, Owner: "l"}},
		}}})
	if status != nfs4OK {
		t.Fatalf("LOCK: status = %d", status)
	}
	nfs4ExpectOp(t, resp, nfs4OpPutRootFH, nfs4OK, nil)
	nfs4ExpectOp(t, resp, nfs4OpLookup, nfs4OK, nil)
	var lock nfs4StateID
	nfs4ExpectOp(t, resp, nfs4OpLock, nfs4OK, &lock)

	if err := os.Chmod(filepath.Join(dir, "f"), 0444); err != nil {
		t.Fatal(err)
	}
	if status := nfs4WriteTo(t, srv, handler, "f", lock, "data"); status != nfs4OK {
		t.Fatalf("WRITE with the lock stateid: status = %d", status)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "f")); string(got) != "data" {
		t.Fatalf("content %q", got)
	}
}

// Opening a directory for writing fails.
func TestNFSv4OpenDirectoryForWritingFails(t *testing.T) {
	srv, handler, dir := newOSModeServer(t)
	if err := os.Mkdir(filepath.Join(dir, "d"), 0755); err != nil {
		t.Fatal(err)
	}
	client := nfs4TestCompoundClient(t, srv, handler, "c")
	status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil}, nfs4OpenFile(client, "d", "o", nil))
	if status == nfs4OK {
		t.Fatal("OPEN of a directory for writing succeeded")
	}
}

// noWriterAtFS opens files that can Seek and Write but not WriteAt, as a
// billy.File need not have WriteAt.
type noWriterAtFS struct{ osModeFS }

type noWriterAtFile struct{ billy.File }

func (f noWriterAtFS) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	file, err := f.Filesystem.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return noWriterAtFile{file}, nil
}

func TestNFSv4WriteThroughFileWithoutWriteAt(t *testing.T) {
	dir := t.TempDir()
	handler := newNFSv4TestHandler(noWriterAtFS{osModeFS{osfs.New(dir), dir}})
	srv := &Server{Handler: handler, ID: [8]byte{1}}
	opened := nfs4OpenCreated(t, srv, handler, nfs4TestCompoundClient(t, srv, handler, "c"))
	if _, ok := srv.nfs4State().heldFile(opened.StateID).file.(interface {
		WriteAt([]byte, int64) (int, error)
	}); ok {
		t.Fatal("the fixture's file has WriteAt")
	}
	for _, w := range []struct {
		off  uint64
		data string
	}{{0, "hello"}, {5, " world"}} {
		status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
			nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
			nfs4TestOp{nfs4OpWrite, nfs4WriteArgs{StateID: opened.StateID, Offset: w.off, Data: []byte(w.data)}})
		if status != nfs4OK {
			t.Fatalf("WRITE at %d: status = %d", w.off, status)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "f")); string(got) != "hello world" {
		t.Fatalf("content %q", got)
	}
}

// WRITEs that race a CLOSE either land or find the open gone; nothing else
// happens, and the race detector has nothing to say.
func TestNFSv4WriteRacesClose(t *testing.T) {
	srv, handler, _ := newOSModeServer(t)
	opened := nfs4OpenCreated(t, srv, handler, nfs4TestCompoundClient(t, srv, handler, "c"))
	held := srv.nfs4State().heldFile(opened.StateID)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if _, err := held.writeAt([]byte("x"), int64(j)); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	status, _ := nfs4RunCompound(t, srv, handler, nfs4TestOp{nfs4OpPutRootFH, nil},
		nfs4TestOp{nfs4OpLookup, nfs4LookupArgs{"f"}},
		nfs4TestOp{nfs4OpClose, nfs4CloseArgs{StateID: opened.StateID}})
	wg.Wait()
	close(errs)
	if status != nfs4OK {
		t.Fatalf("CLOSE: status = %d", status)
	}
	for err := range errs {
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("write racing CLOSE: %v", err)
		}
	}
}
