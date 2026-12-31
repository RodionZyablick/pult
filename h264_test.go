//go:build h264

package main

import (
	"math/rand"
	"testing"
)

func testFrame(w, h, shift int) *Frame {
	f := &Frame{W: w, H: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
	r := rand.New(rand.NewSource(1))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := byte(240)
			if y%18 < 10 && (x+shift+y*7)%9 < r.Intn(9) {
				v = 40
			}
			o := y*f.Stride + x*4
			f.Pix[o], f.Pix[o+1], f.Pix[o+2] = v, v, v
		}
	}
	return f
}

func TestVideoEncoder(t *testing.T) {
	a := testFrame(640, 360, 0)
	e, err := newVideoEncoder(640, 360, 60, 3_000_000)
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	b, key, err := e.encode(a, 1, true, 0, []byte{9})
	if err != nil || !key || b[0] != 9 || b[1] != 0 || b[4] != 1 {
		t.Fatal("первый кадр не ключевой", key, err)
	}
	b2, key, err := e.encode(a, 1, false, 16, nil)
	if err != nil || key || len(b2) > len(b)/2 {
		t.Fatal("повторный кадр слишком большой", len(b), len(b2), key, err)
	}
	e.rate(30, 800_000)
	if _, key, _ = e.encode(a, 1, true, 32, nil); !key {
		t.Fatal("ключевой кадр по запросу не пришёл")
	}
}

func benchEncode(b *testing.B, w, h, n int) {
	fs := []*Frame{testFrame(w, h, 0), testFrame(w, h, 3)}
	e, err := newVideoEncoder(w/n&^1, h/n&^1, 60, 12_000_000)
	if err != nil {
		b.Fatal(err)
	}
	defer e.close()
	for i := 0; b.Loop(); i++ {
		if _, _, err := e.encode(fs[i/4%2], n, false, int64(i*16), nil); err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkEncode1080p(b *testing.B)    { benchEncode(b, 1920, 1080, 1) }
func BenchmarkEncode4KHalved(b *testing.B) { benchEncode(b, 3840, 2160, 2) }
