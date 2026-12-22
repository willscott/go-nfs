package nfs

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"

	"github.com/go-git/go-billy/v5"
)

// A v3 filename is a component, not necessarily UTF-8.
func validLinkName(name string) bool {
	return name != "." && !strings.ContainsAny(name, "/\x00") && filepath.IsLocal(name) && filepath.Base(name) == name
}

// billy has no pathconf. Report the protocol ceiling for a writable
// Linker; the filesystem can still refuse a link with EMLINK.
func linkMax(h Handler, f billy.Filesystem) uint32 {
	if _, ok := h.Change(f).(Linker); ok && billy.CapabilityCheck(f, billy.WriteCapability) {
		return ^uint32(0)
	}
	return 1
}

// A LINK has two independently supplied handles. Never interpret a source
// path from another export in the destination's filesystem.
func link(h Handler, source billy.Filesystem, path []string, target billy.Filesystem, dest []string) error {
	if !reflect.DeepEqual(source, target) {
		return &NFSStatusError{NFSStatusXDev, nil}
	}
	if !billy.CapabilityCheck(target, billy.WriteCapability) {
		return &NFSStatusError{NFSStatusROFS, os.ErrPermission}
	}
	l, ok := h.Change(target).(Linker)
	if !ok {
		return &NFSStatusError{NFSStatusNotSupp, nil}
	}
	oldname := source.Join(path...)
	info, err := source.Lstat(oldname)
	if err != nil {
		return linkError(err)
	}
	if info.IsDir() {
		return &NFSStatusError{NFSStatusPerm, nil}
	}
	if err := l.Link(oldname, target.Join(dest...)); err != nil {
		return linkError(err)
	}
	return nil
}

func linkError(err error) *NFSStatusError {
	var status NFSStatus
	var nerr *NFSStatusError
	switch {
	case errors.As(err, &nerr):
		return nerr
	case errors.Is(err, os.ErrExist):
		status = NFSStatusExist
	case errors.Is(err, os.ErrNotExist):
		status = NFSStatusNoEnt
	case errors.Is(err, syscall.EXDEV):
		status = NFSStatusXDev
	case errors.Is(err, syscall.EMLINK):
		status = NFSStatusMlink
	case errors.Is(err, syscall.EROFS):
		status = NFSStatusROFS
	case errors.Is(err, syscall.EPERM):
		status = NFSStatusPerm
	case errors.Is(err, os.ErrPermission):
		status = NFSStatusAccess
	case errors.Is(err, syscall.ENOTDIR):
		status = NFSStatusNotDir
	case errors.Is(err, syscall.ENAMETOOLONG):
		status = NFSStatusNameTooLong
	case errors.Is(err, os.ErrInvalid), errors.Is(err, syscall.EINVAL):
		status = NFSStatusInval
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, syscall.ENOTSUP):
		status = NFSStatusNotSupp
	default:
		status = statusFromWriteError(err)
	}
	return &NFSStatusError{status, err}
}
