package nfs

import (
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
	// The reported size only hints at where the file ends; readUpTo grows its
	// buffer as data arrives so a small READ of a small file stays small.
	info, err := current.fs.Stat(current.fullPath())
	if err != nil {
		return nfs4StatusFromErr(err)
	}
	file, err := current.fs.Open(current.fullPath())
	if err != nil {
		return nfs4StatusFromErr(err)
	}
	defer func() { _ = file.Close() }()

	data, eof, err := readUpTo(file, req.Offset, min(uint64(req.Count), nfs4MaxRead), info.Size())
	if err != nil {
		return nfs4StatusFromErr(err)
	}
	return nfs4Encode(res, nfs4ReadRes{EOF: eof, Data: data})
}
