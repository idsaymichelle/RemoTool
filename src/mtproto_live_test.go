package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestMTLiveHandshake(t *testing.T) {
	if os.Getenv("REMOTOOL_MT_LIVE") != "1" {
		t.Skip("set REMOTOOL_MT_LIVE=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, dc := range []int{2, 4} {
		tr, err := mtDial(ctx, mtDCAddrs[dc][0]+":443")
		if err != nil {
			t.Fatal(err)
		}
		clk := &mtClock{}
		res, err := mtHandshake(tr, clk, dc)
		if err != nil {
			t.Fatalf("dc%d handshake: %v", dc, err)
		}
		c := mtNewConn(dc, tr, clk, res.key[:], res.salt, nil)
		for i := 0; i < 2; i++ {
			if err := c.ping(ctx); err != nil {
				t.Fatalf("dc%d ping %d: %v", dc, i, err)
			}
		}
		t.Logf("dc%d: handshake ok, 2 encrypted pings ok, clock offset %ds", dc, clk.offset())
		saved := apiID
		apiID = 1
		cfg, err := c.call(ctx, mtWrapInit(mtHelpGetConfig()))
		apiID = saved
		t.Logf("dc%d: getConfig -> %d bytes, err=%v", dc, len(cfg), err)
		var re *mtRPCError
		if err != nil && !errors.As(err, &re) {
			t.Fatal(err)
		}
		c.close(errMTConnClosed)
	}
}
