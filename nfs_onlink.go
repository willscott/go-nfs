package nfs

import (
	"bytes"
	"context"

	"github.com/willscott/go-nfs-client/nfs/xdr"
)

type linkArgs struct {
	File []byte
	Link DirOpArg
}

func onLink(ctx context.Context, w *response, userHandle Handler) error {
	// LINK3resfail carries both post_op_attr and wcc_data (RFC 1813, 3.3.15).
	w.errorFmt = errFormatterWithBody(make([]byte, 12))
	var req linkArgs
	if err := xdrRead(w.req.Body, &req); err != nil {
		return &NFSStatusError{NFSStatusInval, err}
	}
	source, path, err := userHandle.FromHandle(req.File)
	if err != nil {
		return &NFSStatusError{NFSStatusStale, err}
	}
	target, dir, err := userHandle.FromHandle(req.Link.Handle)
	if err != nil {
		return &NFSStatusError{NFSStatusStale, err}
	}
	name := string(req.Link.Filename)
	if len(name) > PathNameMax {
		return &NFSStatusError{NFSStatusNameTooLong, nil}
	}
	if !validLinkName(name) {
		return &NFSStatusError{NFSStatusInval, nil}
	}
	fullPath := target.Join(dir...)
	info, err := target.Lstat(fullPath)
	if err != nil {
		return linkError(err)
	}
	if !info.IsDir() {
		return &NFSStatusError{NFSStatusNotDir, nil}
	}
	before := ToFileAttribute(info, fullPath).AsCache()
	if err := link(userHandle, source, path, target, joinPath(dir, name)); err != nil {
		return err
	}
	var writer bytes.Buffer
	if err := xdr.Write(&writer, uint32(NFSStatusOk)); err != nil {
		return &NFSStatusError{NFSStatusServerFault, err}
	}
	if err := WritePostOpAttrs(&writer, tryStat(source, path)); err != nil {
		return &NFSStatusError{NFSStatusServerFault, err}
	}
	if err := WriteWcc(&writer, before, tryStat(target, dir)); err != nil {
		return &NFSStatusError{NFSStatusServerFault, err}
	}
	if err := w.Write(writer.Bytes()); err != nil {
		return &NFSStatusError{NFSStatusServerFault, err}
	}
	return nil
}
