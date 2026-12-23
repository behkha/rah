// icons draws the app's icons: three lanes, two of them stopped, one that gets through.
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

type bar struct {
	x, y, w, h, r float64
	c             color.NRGBA
}

// draw paints rounded bars, given in a 100 x 100 square, with 6 x 6 samples per pixel.
func draw(size int, bars []bar) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const n = 6
	for py := range size {
		for px := range size {
			var r, g, b, a float64
			for s := range n * n {
				x := (float64(px) + (float64(s%n)+.5)/n) / float64(size) * 100
				y := (float64(py) + (float64(s/n)+.5)/n) / float64(size) * 100
				var top *bar
				for i := range bars {
					k := &bars[i]
					dx := math.Max(math.Abs(x-k.x-k.w/2)-k.w/2+k.r, 0)
					dy := math.Max(math.Abs(y-k.y-k.h/2)-k.h/2+k.r, 0)
					if dx*dx+dy*dy <= k.r*k.r {
						top = k
					}
				}
				if top != nil {
					al := float64(top.c.A) / 255
					r, g, b, a = r+float64(top.c.R)*al, g+float64(top.c.G)*al, b+float64(top.c.B)*al, a+al
				}
			}
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(r/a + .5), uint8(g/a + .5), uint8(b/a + .5), uint8(a/(n*n)*255 + .5)})
			}
		}
	}
	return img
}

func encode(img image.Image) []byte {
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func ico(sizes []int, bars []bar) []byte {
	var head, body bytes.Buffer
	binary.Write(&head, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	for _, s := range sizes {
		p := encode(draw(s, bars))
		head.Write([]byte{byte(s % 256), byte(s % 256), 0, 0})
		binary.Write(&head, binary.LittleEndian, []uint16{1, 32})
		binary.Write(&head, binary.LittleEndian, []uint32{uint32(len(p)), uint32(6 + 16*len(sizes) + body.Len())})
		body.Write(p)
	}
	return append(head.Bytes(), body.Bytes()...)
}

func main() {
	ink, white, grey := color.NRGBA{20, 20, 19, 255}, color.NRGBA{255, 255, 255, 255}, color.NRGBA{110, 110, 108, 255}
	lanes := func(x, w, y, h, gap float64, through, stopped color.NRGBA, full bool) []bar {
		long := w
		if !full {
			long = w * .46
		}
		return []bar{{x, y, w * .46, h, h / 2, stopped}, {x, y + h + gap, long, h, h / 2, through}, {x, y + 2*(h+gap), w * .46, h, h / 2, stopped}}
	}
	mac := append([]bar{{10, 10, 80, 80, 18, ink}}, lanes(25, 50, 30.5, 9, 6, white, grey, true)...) // Apple's icon grid leaves a margin
	win := append([]bar{{2, 2, 96, 96, 14, ink}}, lanes(20, 60, 26, 12, 6, white, grey, true)...)
	black := color.NRGBA{0, 0, 0, 255}
	faint := color.NRGBA{0, 0, 0, 120}
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join("icons", name), b, 0o644); err != nil {
			panic(err)
		}
	}
	write("app.png", encode(draw(512, mac)))
	write("tray-on.png", encode(draw(44, lanes(10, 80, 19, 14, 10, black, black, true))))
	write("tray-off.png", encode(draw(44, lanes(10, 80, 19, 14, 10, faint, faint, false))))
	write("app.ico", ico([]int{16, 24, 32, 48, 64, 256}, win))
	write("tray-on.ico", ico([]int{16, 20, 24, 32, 48}, win))
	off := append([]bar{{2, 2, 96, 96, 14, grey}}, lanes(20, 60, 26, 12, 6, white, white, false)...)
	write("tray-off.ico", ico([]int{16, 20, 24, 32, 48}, off))
	set, _ := os.MkdirTemp("", "rah*.iconset")
	defer os.RemoveAll(set)
	for _, s := range []int{16, 32, 128, 256, 512} {
		for k, suffix := range map[int]string{1: "", 2: "@2x"} {
			os.WriteFile(filepath.Join(set, "icon_"+strconv.Itoa(s)+"x"+strconv.Itoa(s)+suffix+".png"), encode(draw(s*k, mac)), 0o644)
		}
	}
	if out, err := exec.Command("iconutil", "-c", "icns", set, "-o", "icons/app.icns").CombinedOutput(); err != nil {
		println(string(out))
	}
}
