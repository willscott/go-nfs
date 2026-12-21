package nfs

import (
	"errors"
	"io"
	"os"
)

type nfs4WriteArgs struct {
	StateID nfs4StateID
	Offset  uint64
	Stable  uint32
	Data    []byte
}

type nfs4WriteRes struct {
	Count     uint32
	Committed uint32
	Verf      [8]byte
}

func nfs4OnWrite(c *nfs4Compound, args io.Reader, res io.Writer) nfs4Status {
	var req nfs4WriteArgs
	if err := xdrReadLimited(args, &req, nfs4MaxWrite); err != nil {
		return nfs4ErrBadXDR
	}
	if req.Stable > uint32(fileSync) {
		return nfs4ErrInval
	}
	current, status := c.requireCurrent()
	if status != nfs4OK {
		return status
	}
	if status := current.ensureWritable(); status != nfs4OK {
		return status
	}
	if status := c.w.Server.nfs4State().checkIO(req.StateID); status != nfs4OK {
		return status
	}
	// The open that wrote the file's descriptor keeps it, whatever the file's
	// mode is now.
	if held := c.w.Server.nfs4State().heldFile(req.StateID); held != nil {
		// The descriptor writes to the file the stateid was opened for, so
		// the current filehandle must name that file. Compare by fileid, not
		// path, since the file may have been renamed while open.
		fileid, err := nfs4FileID(current.fs, current.fullPath())
		if err != nil {
			return nfs4StatusFromErr(err)
		}
		if fileid != held.fileid {
			return nfs4ErrBadStateID
		}
		n, err := held.writeAt(req.Data, int64(req.Offset))
		if errors.Is(err, os.ErrClosed) {
			// The open ended while this WRITE ran.
			return nfs4ErrBadStateID
		}
		if err != nil {
			return nfs4StatusFromErr(err)
		}
		return nfs4Encode(res, nfs4WriteRes{Count: uint32(n), Committed: uint32(fileSync), Verf: c.w.Server.ID})
	}
	info, err := current.fs.Stat(current.fullPath())
	if err != nil {
		return nfs4StatusFromErr(err)
	}
	if !info.Mode().IsRegular() {
		return nfs4ErrInval
	}
	file, err := current.fs.OpenFile(current.fullPath(), os.O_RDWR, info.Mode().Perm())
	if err != nil {
		return nfs4StatusFromErr(err)
	}
	if req.Offset > 0 {
		if _, err := file.Seek(int64(req.Offset), io.SeekStart); err != nil {
			_ = file.Close()
			return nfs4StatusFromErr(err)
		}
	}
	n, err := file.Write(req.Data)
	if err != nil {
		_ = file.Close()
		return nfs4StatusFromErr(err)
	}
	if err := file.Close(); err != nil {
		return nfs4StatusFromErr(err)
	}
	return nfs4Encode(res, nfs4WriteRes{Count: uint32(n), Committed: uint32(fileSync), Verf: c.w.Server.ID})
}
