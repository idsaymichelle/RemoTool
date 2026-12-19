package main

import "testing"

func TestTopCPUSortedAndLimited(t *testing.T) {
	got := topCPU(3)
	if len(got) > 3 {
		t.Fatalf("len=%d", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i].CPU > got[i-1].CPU {
			t.Fatal("not sorted desc")
		}
	}
}

func TestNetRatesNoPanic(t *testing.T) {
	rx, tx, ok := netRates()
	if ok && (rx < 0 || tx < 0) {
		t.Fatalf("negative rates %v %v", rx, tx)
	}
}
