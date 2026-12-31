package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"sync"
)

const tile = 64

// tiler помнит, что уже показано на клиенте, и находит изменившиеся участки.
type tiler struct {
	prev  *image.RGBA
	cols  int
	rows  int
	lossy []bool // плитки, отправленные в пониженном качестве
}

func (t *tiler) reset() { t.prev = nil }

// diff возвращает изменившиеся плитки и запоминает новый кадр.
func (t *tiler) diff(cur *image.RGBA) []bool {
	b := cur.Bounds()
	full := t.prev == nil || t.prev.Bounds() != b
	if full {
		t.prev = image.NewRGBA(b)
		t.cols, t.rows = (b.Dx()+tile-1)/tile, (b.Dy()+tile-1)/tile
		t.lossy = make([]bool, t.cols*t.rows)
	}
	dirty := make([]bool, t.cols*t.rows)
	for y := 0; y < b.Dy(); y++ {
		a, p := cur.Pix[y*cur.Stride:][:b.Dx()*4], t.prev.Pix[y*t.prev.Stride:][:b.Dx()*4]
		if !full && bytes.Equal(a, p) {
			continue
		}
		row := y / tile * t.cols
		for c := 0; c < t.cols; c++ {
			if dirty[row+c] {
				continue
			}
			lo, hi := c*tile*4, min((c+1)*tile*4, len(a))
			if full || !bytes.Equal(a[lo:hi], p[lo:hi]) {
				dirty[row+c] = true
			}
		}
		copy(p, a)
	}
	return dirty
}

// rects склеивает плитки в прямоугольники; высота ограничена, чтобы сжимать параллельно.
func (t *tiler) rects(m []bool) []image.Rectangle {
	var out []image.Rectangle
	open := map[[2]int]int{}
	for r := 0; r < t.rows; r++ {
		next := map[[2]int]int{}
		for c := 0; c < t.cols; {
			if !m[r*t.cols+c] {
				c++
				continue
			}
			s := c
			for c < t.cols && m[r*t.cols+c] {
				c++
			}
			k := [2]int{s, c}
			if i, ok := open[k]; ok && out[i].Dy() < 4*tile {
				out[i].Max.Y += tile
				next[k] = i
			} else {
				out = append(out, image.Rect(s*tile, r*tile, c*tile, (r+1)*tile))
				next[k] = len(out) - 1
			}
		}
		open = next
	}
	for i := range out {
		out[i] = out[i].Intersect(t.prev.Bounds())
	}
	return out
}

// encodeFrame: u8 тип=1, u32 номер, u16 ширина, u16 высота, u16 число плиток,
// затем для каждой: u16 x, y, w, h, u32 длина, JPEG.
func encodeFrame(img *image.RGBA, seq uint32, rs []image.Rectangle, q int) ([]byte, error) {
	parts := make([][]byte, len(rs))
	errs := make([]error, len(rs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, r := range rs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			var b bytes.Buffer
			errs[i] = jpeg.Encode(&b, img.SubImage(r), &jpeg.Options{Quality: q})
			parts[i] = b.Bytes()
		}()
	}
	wg.Wait()
	be := binary.BigEndian
	out := be.AppendUint32([]byte{1}, seq)
	for _, v := range []int{img.Bounds().Dx(), img.Bounds().Dy(), len(rs)} {
		out = be.AppendUint16(out, uint16(v))
	}
	for i, r := range rs {
		if errs[i] != nil {
			return nil, errs[i]
		}
		for _, v := range []int{r.Min.X, r.Min.Y, r.Dx(), r.Dy()} {
			out = be.AppendUint16(out, uint16(v))
		}
		out = be.AppendUint32(out, uint32(len(parts[i])))
		out = append(out, parts[i]...)
	}
	return out, nil
}

// shrink уменьшает картинку в n раз усреднением.
func shrink(src *image.RGBA, n int) *image.RGBA {
	if n <= 1 {
		return src
	}
	w, h := src.Bounds().Dx()/n, src.Bounds().Dy()/n
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b int
			for j := 0; j < n; j++ {
				p := src.Pix[(y*n+j)*src.Stride+x*n*4:]
				for i := 0; i < n*4; i += 4 {
					r += int(p[i])
					g += int(p[i+1])
					b += int(p[i+2])
				}
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			o[0], o[1], o[2], o[3] = uint8(r/(n*n)), uint8(g/(n*n)), uint8(b/(n*n)), 255
		}
	}
	return dst
}
