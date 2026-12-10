package nfs

import (
	"bytes"
	"context"

	"github.com/willscott/go-nfs-client/nfs/xdr"
)

const (
	mountServiceID = 100005
)

func init() {
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcNull), onMountNull)
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcMount), onMount)
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcUmnt), onUMount)
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcUmntAll), onUMountAll)
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcExport), onExport)
}

func onMountNull(ctx context.Context, w *response, userHandle Handler) error {
	return w.writeHeader(ResponseCodeSuccess)
}

func onMount(ctx context.Context, w *response, userHandle Handler) error {
	// TODO: auth check.
	dirpath, err := xdrReadOpaque(w.req.Body)
	if err != nil {
		return err
	}
	mountReq := MountRequest{Header: w.req.Header, Dirpath: dirpath}
	status, handle, flavors := userHandle.Mount(ctx, w.conn, mountReq)

	if err := w.writeHeader(ResponseCodeSuccess); err != nil {
		return err
	}

	writer := bytes.NewBuffer([]byte{})
	if err := xdr.Write(writer, uint32(status)); err != nil {
		return err
	}

	rootHndl := userHandle.ToHandle(handle, []string{})

	if status == MountStatusOk {
		_ = xdr.Write(writer, rootHndl)
		_ = xdr.Write(writer, flavors)
	}
	return w.Write(writer.Bytes())
}

func onUMount(ctx context.Context, w *response, userHandle Handler) error {
	_, err := xdrReadOpaque(w.req.Body)
	if err != nil {
		return err
	}

	return w.writeHeader(ResponseCodeSuccess)
}

func onUMountAll(ctx context.Context, w *response, userHandle Handler) error {
	return w.writeHeader(ResponseCodeSuccess)
}

func onExport(ctx context.Context, w *response, userHandle Handler) error {
	var exports []Export
	if eh, ok := userHandle.(ExportHandler); ok {
		exports = eh.Exports()
	}
	if len(exports) == 0 {
		exports = []Export{{Dir: "/"}}
	}

	if err := w.writeHeader(ResponseCodeSuccess); err != nil {
		return err
	}

	writer := bytes.NewBuffer([]byte{})

	for _, e := range exports {
		// value-follows boolean for this export entry
		if err := xdr.Write(writer, uint32(1)); err != nil {
			return err
		}
		// ex_dir
		if err := xdr.Write(writer, []byte(e.Dir)); err != nil {
			return err
		}
		// ex_groups - linked list of group name strings
		for _, g := range e.Groups {
			if err := xdr.Write(writer, uint32(1)); err != nil {
				return err
			}
			if err := xdr.Write(writer, []byte(g)); err != nil {
				return err
			}
		}
		// terminator for ex_groups
		if err := xdr.Write(writer, uint32(0)); err != nil {
			return err
		}
	}
	// terminator for ex_next (end of exports list)
	if err := xdr.Write(writer, uint32(0)); err != nil {
		return err
	}

	return w.Write(writer.Bytes())
}
