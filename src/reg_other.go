//go:build !windows

package main

func init() {
	rgBE = rgBackend{
		List:      func(rgPath) (rgKeyInfo, error) { return rgKeyInfo{}, errRgOther },
		Get:       func(rgPath, string) (rgValue, error) { return rgValue{}, errRgOther },
		Set:       func(rgPath, string, uint32, []byte) error { return errRgOther },
		CreateKey: func(rgPath) error { return errRgOther },
		DelValue:  func(rgPath, string) error { return errRgOther },
		DelKey:    func(rgPath, bool) error { return errRgOther },
	}
}
