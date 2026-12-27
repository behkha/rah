// icons draws the app's icons: an R whose leg is a road that comes towards you and leaves the picture. Rah means road, and the
// app looks for the way out. The road is lit, by the clock on Windows only while there is a connection. Run it in the project's
// folder, on any system.
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// shape says whether a point lies in it. Everything is given in a square of 100 x 100.
type shape func(x, y float64) bool

type layer struct {
	shape
	paint func(y float64) color.NRGBA
}

func plain(c color.NRGBA) func(float64) color.NRGBA { return func(float64) color.NRGBA { return c } }

// box is a rectangle with round corners: one radius for the left side, one for the right.
func box(x, y, w, h, left, right float64) shape {
	return func(px, py float64) bool {
		if px < x || px > x+w || py < y || py > y+h {
			return false
		}
		r, dx := left, x+left-px
		if px > x+w/2 {
			r, dx = right, px-(x+w-right)
		}
		dy := math.Max(y+r-py, py-(y+h-r))
		return dx <= 0 || dy <= 0 || dx*dx+dy*dy <= r*r
	}
}

func (a shape) and(b shape) shape { return func(x, y float64) bool { return a(x, y) && b(x, y) } }
func (a shape) but(b shape) shape { return func(x, y float64) bool { return a(x, y) && !b(x, y) } }
func (a shape) or(b shape) shape  { return func(x, y float64) bool { return a(x, y) || b(x, y) } }

// at puts a shape somewhere else, k times as large.
func (a shape) at(dx, dy, k float64) shape {
	return func(x, y float64) bool { return a((x-dx)/k, (y-dy)/k) }
}

// road is the leg of the R, between two heights. part 1 is its whole width, less is only its middle.
func road(from, to, part float64) shape {
	return func(x, y float64) bool {
		t := (y - 57) / 47 // 0 where it comes out from under the letter, 1 below the edge of the picture
		return y >= from && y <= to && math.Abs(x-(50.5+31.5*t)) <= (14.5+27*t)/2*part
	}
}

// letter is the rest of the R. w is how thick its strokes are.
func letter(w float64) shape {
	head := box(23, 18, 54, 45, 4, 22.5).but(box(23+w, 18+w, 54-2*w, 45-2*w, 1, 22.5-w))
	return head.or(box(23, 18, w, 64, 2, 2)).or(box(23, 40, w, 20, 0, 0))
}

var (
	ink, white   = color.NRGBA{20, 20, 19, 255}, color.NRGBA{255, 255, 255, 255}
	amber, grey  = color.NRGBA{255, 190, 46, 255}, color.NRGBA{110, 110, 108, 255}
	black, faint = color.NRGBA{0, 0, 0, 255}, color.NRGBA{0, 0, 0, 120}

	line = road(66.5, 71, .19).or(road(76, 83, .19)).or(road(90, 104, .19)) // in the middle of the road
)

// light is white where the road leaves the letter, so that the two are one R, and turns into amber on the way.
func light(y float64) color.NRGBA {
	t := min(max((y-64)/30, 0), 1)
	mix := func(a, b uint8) uint8 { return uint8(float64(a)*(1-t) + float64(b)*t + .5) }
	return color.NRGBA{mix(white.R, amber.R), mix(white.G, amber.G), mix(white.B, amber.B), 255}
}

// tile is the sign on a tile, w wide, x from the edge. Below 40 pixels the line in the road would only be dirt, and the letter
// gets more weight.
func tile(size int, on bool, x, w, r float64) []layer {
	k, back := w/100, box(x, x, w, w, r, r)
	put := func(s shape) shape { return s.at(x, x, k).and(back) }
	lit := func(y float64) color.NRGBA { return light((y - x) / k) }
	switch {
	case !on:
		return []layer{{back, plain(grey)}, {put(letter(16).or(road(50, 104, 1))), plain(white)}}
	case size < 40:
		return []layer{{back, plain(ink)}, {put(road(50, 104, 1)), lit}, {put(letter(16)), plain(white)}}
	}
	return []layer{{back, plain(ink)}, {put(road(50, 104, 1).but(line)), lit}, {put(letter(14.5)), plain(white)}}
}

// draw paints layers, the last one on top, with 8 x 8 samples per pixel.
func draw(size int, layers []layer) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const n = 8
	for py := range size {
		for px := range size {
			var r, g, b, a float64
			for s := range n * n {
				x := (float64(px) + (float64(s%n)+.5)/n) / float64(size) * 100
				y := (float64(py) + (float64(s/n)+.5)/n) / float64(size) * 100
				for i := len(layers) - 1; i >= 0; i-- {
					if layers[i].shape(x, y) {
						c := layers[i].paint(y)
						al := float64(c.A) / 255
						r, g, b, a = r+float64(c.R)*al, g+float64(c.G)*al, b+float64(c.B)*al, a+al
						break
					}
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

// ico packs pictures for Windows.
func ico(sizes []int, of func(size int) []layer) []byte {
	var head, body bytes.Buffer
	binary.Write(&head, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	for _, s := range sizes {
		p := encode(draw(s, of(s)))
		head.Write([]byte{byte(s % 256), byte(s % 256), 0, 0})
		binary.Write(&head, binary.LittleEndian, []uint16{1, 32})
		binary.Write(&head, binary.LittleEndian, []uint32{uint32(len(p)), uint32(6 + 16*len(sizes) + body.Len())})
		body.Write(p)
	}
	return append(head.Bytes(), body.Bytes()...)
}

// icns packs pictures for the Mac the way its own iconutil does: the two smallest as bare channels, the others as PNG.
func icns(of func(size int) []layer) []byte {
	var body bytes.Buffer
	for _, e := range []struct {
		kind string
		size int
	}{{"ic04", 16}, {"ic11", 32}, {"ic05", 32}, {"ic12", 64}, {"ic07", 128}, {"ic13", 256}, {"ic08", 256}, {"ic14", 512}, {"ic09", 512}, {"ic10", 1024}} {
		img := draw(e.size, of(e.size))
		data := encode(img)
		if e.kind == "ic04" || e.kind == "ic05" {
			data = []byte("ARGB")
			for _, channel := range []int{3, 0, 1, 2} {
				one := make([]byte, 0, e.size*e.size)
				for i := channel; i < len(img.Pix); i += 4 {
					one = append(one, img.Pix[i])
				}
				data = append(data, pack(one)...)
			}
		}
		body.WriteString(e.kind)
		binary.Write(&body, binary.BigEndian, uint32(8+len(data)))
		body.Write(data)
	}
	return append(binary.BigEndian.AppendUint32([]byte("icns"), uint32(8+body.Len())), body.Bytes()...)
}

// pack shortens runs: 0 to 127 and one more byte as they are, or 128 to 255 for 3 to 130 times the same byte.
func pack(in []byte) (out []byte) {
	for i := 0; i < len(in); {
		same := func(at int) (n int) {
			for at+n < len(in) && n < 130 && in[at+n] == in[at] {
				n++
			}
			return
		}
		if n := same(i); n >= 3 {
			out = append(out, byte(n+125), in[i])
			i += n
			continue
		}
		end := i + 1
		for end < len(in) && end-i < 128 && same(end) < 3 {
			end++
		}
		out = append(append(out, byte(end-i-1)), in[i:end]...)
		i = end
	}
	return
}

func main() {
	write := func(to string, b []byte) {
		if err := os.WriteFile(filepath.FromSlash(to), b, 0o644); err != nil {
			panic(err)
		}
	}
	mac := func(size int) []layer { return tile(size, true, 10, 80, 18) } // Apple's icon grid leaves a margin
	win := func(size int) []layer { return tile(size, true, 2, 96, 14) }
	write("icons/app.png", encode(draw(512, mac(512))))
	write("icons/app.icns", icns(mac))
	write("icons/app.ico", ico([]int{16, 24, 32, 48, 64, 256}, win))
	write("winres/icon.ico", ico([]int{16, 24, 32, 48, 64, 256}, win))

	// In the Mac's menu bar the sign stands alone, in one colour that the system chooses. On Windows it has the tile.
	bare := letter(15).or(road(50, 82, 1)).at(-16, -13, 1.26)
	write("icons/tray-on.png", encode(draw(44, []layer{{bare, plain(black)}})))
	write("icons/tray-off.png", encode(draw(44, []layer{{bare, plain(faint)}})))
	write("icons/tray-on.ico", ico([]int{16, 20, 24, 32, 48}, win))
	write("icons/tray-off.ico", ico([]int{16, 20, 24, 32, 48}, func(size int) []layer { return tile(size, false, 2, 96, 14) }))
}
