package main

import "testing"

func TestAskCancelBeforeMsgKnown(t *testing.T) {
	askings = map[int64]*askState{7: {}}
	defer func() { askings = map[int64]*askState{} }()
	oldCb := cbMsg
	cbMsg = 55
	defer func() { cbMsg = oldCb }()
	extButtons["ask"](7, "x")
	if askings[7] != nil {
		t.Fatal("question still pending after Cancel")
	}
}
