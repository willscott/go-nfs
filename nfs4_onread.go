package nfs

import (
	"errors"
	"io"
)

type nfs4ReadArgs struct {
	StateID nfs4StateID
	Offset  uint64
	Count   uint32
}

type nfs4ReadRes struct {
	EOF  bool
	Data []byte
}

func nfs4OnRead(c *nfs4Compound, args io.Reader, res io.Writer) nfs4Status {
	var req nfs4ReadArgs
	if status := nfs4Decode(args, &req); status != nfs4OK {
		return status
	}
	current, status := c.requireCurrent()
	if status != nfs4OK {
		return status
	}
	if status := c.w.Server.nfs4State().checkIO(req.StateID); status != nfs4OK {
		return status
	}
	// Size the buffer by what the file can return, not by the count the
	// client asks for, so a small READ of a small file stays small.
	info, err := current.fs.Stat(current.fullPath())
	if err != nil {
		return nfs4StatusFromErr(err)
	}
	size := uint64(max(info.Size(), 0))
	var count uint64
	if req.Offset < size {
		count = min(uint64(req.Count), nfs4MaxRead, size-req.Offset)
	}
	file, err := current.fs.Open(current.fullPath())
	if err != nil {
		return nfs4StatusFromErr(err)
	}
	defer func() { _ = file.Close() }()

	data := make([]byte, count)
	n, err := file.ReadAt(data, int64(req.Offset))
	if err != nil && !errors.Is(err, io.EOF) {
		return nfs4StatusFromErr(err)
	}
	eof := errors.Is(err, io.EOF) || req.Offset+uint64(n) >= size
	return nfs4Encode(res, nfs4ReadRes{EOF: eof, Data: data[:n]})
}
