//go:build !windows

package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"runtime"
)

func captureScreen(path string) error {
	os.Remove(path)
	if runtime.GOOS == "darwin" {
		run("screencapture", "-x", path)
	} else {
		run("import", "-window", "root", path)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
		return fmt.Errorf("screenshot was not created")
	}
	return nil
}

func captureScreenMon(path string, mon int) error { return captureScreen(path) }

func initDPI() {}

func scrMonitors() []scrMon { return []scrMon{{0, 0, 1920, 1080, 0, 0, 1920, 1080, true}} }

func scrCursorPos() (int, int, bool) { return 0, 0, false }

func scrGrabArea(x, y, w, h, dw, dh int, cursor bool) (*image.RGBA, error) {
	f, err := os.CreateTemp("", "scr*.png")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	f.Close()
	defer os.Remove(path)
	if err := captureScreen(path); err != nil {
		return nil, err
	}
	f, err = os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	rgba := image.NewRGBA(src.Bounds())
	for yy := 0; yy < rgba.Rect.Dy(); yy++ {
		for xx := 0; xx < rgba.Rect.Dx(); xx++ {
			rgba.Set(xx, yy, src.At(src.Bounds().Min.X+xx, src.Bounds().Min.Y+yy))
		}
	}
	return liveResample(rgba, image.Rect(x, y, x+w, y+h), dw, dh), nil
}
