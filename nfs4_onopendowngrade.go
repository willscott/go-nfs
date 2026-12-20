package nfs

import "io"

type nfs4OpenDowngradeArgs struct {
	StateID     nfs4StateID
	Seqid       uint32
	ShareAccess uint32
	ShareDeny   uint32
}

// nfs4OnOpenDowngrade has no share reservations to narrow, since opens take
// none. It moves the open's stateid on, and releases the descriptor of an open
// that no longer writes.
func nfs4OnOpenDowngrade(c *nfs4Compound, args io.Reader, res io.Writer) nfs4Status {
	var req nfs4OpenDowngradeArgs
	if status := nfs4Decode(args, &req); status != nfs4OK {
		return status
	}
	if _, status := c.requireCurrent(); status != nfs4OK {
		return status
	}
	id, status := c.w.Server.nfs4State().downgradeOpen(req.StateID, req.ShareAccess)
	if status != nfs4OK {
		return status
	}
	return nfs4Encode(res, id)
}
