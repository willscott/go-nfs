package nfs

import (
	"io"
	"unicode/utf8"
)

type nfs4LinkArgs struct {
	Name string
}

// LINK leaves the target directory current and the source file saved.
func nfs4OnLink(c *nfs4Compound, args io.Reader, res io.Writer) nfs4Status {
	var req nfs4LinkArgs
	if status := nfs4Decode(args, &req); status != nfs4OK {
		return status
	}
	if c.saved == nil {
		return nfs4ErrNoFileHandle
	}
	source := c.saved
	target, status := c.requireCurrent()
	if status != nfs4OK {
		return status
	}
	if req.Name == "" || !utf8.ValidString(req.Name) {
		return nfs4ErrInval
	}
	if len(req.Name) > PathNameMax {
		return nfs4ErrNameTooLong
	}
	if !validLinkName(req.Name) {
		return nfs4ErrBadName
	}
	if status := target.ensureDir(); status != nfs4OK {
		return status
	}
	before := target.changeID()
	if err := link(c.handler, source.fs, source.path, target.fs, target.child(req.Name)); err != nil {
		return nfs4StatusFromErr(err)
	}
	return nfs4Encode(res, nfs4ChangeInfo{Before: before, After: target.changeID()})
}
