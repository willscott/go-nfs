package nfs_test

import (
	"testing"

	nfs "github.com/willscott/go-nfs"
	"github.com/willscott/go-nfs/helpers"
	"github.com/willscott/go-nfs/helpers/memfs"

	nfsc "github.com/willscott/go-nfs-client/nfs"
	rpc "github.com/willscott/go-nfs-client/nfs/rpc"
)

func TestMountUmntAll(t *testing.T) {
	handler := helpers.NewNullAuthHandler(memfs.New())
	addr := startTestServer(t, helpers.NewCachingHandler(handler, 1024))

	c, err := rpc.DialTCP("tcp", addr, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if _, err := c.Call(&rpc.Header{
		Rpcvers: 2,
		Prog:    nfsc.MountProg,
		Vers:    nfsc.MountVers,
		Proc:    uint32(nfs.MountProcUmntAll),
		Cred:    rpc.AuthNull,
		Verf:    rpc.AuthNull,
	}); err != nil {
		t.Fatalf("UMNTALL: %v", err)
	}
}
