//go:build !windows

package main

// Демонстрационный экран: только для проверки интерфейса на Linux и Mac.

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

var demo struct {
	sync.Mutex
	x, y  int
	clip  string
	n     int
	marks []image.Point
}

func platformInit() {}

type demoCap struct {
	img   *image.RGBA
	f     *Frame
	start time.Time
}

func newCapturer() Capturer {
	return &demoCap{image.NewRGBA(image.Rect(0, 0, 1920, 1080)), newFrame(1920, 1080), time.Now()}
}

func (c *demoCap) Displays() []Display { return []Display{{0, 0, 1920, 1080}, {1920, 0, 1920, 1080}} }
func (c *demoCap) Close()              {}
func (c *demoCap) SetCompat(bool)      {}
func (c *demoCap) Method() string      { return "демо" }
func (c *demoCap) Cursor() (int, int, string, bool) {
	demo.Lock()
	defer demo.Unlock()
	if demo.x > 200 && demo.x < 1500 && demo.y > 160 && demo.y < 900 {
		return demo.x, demo.y, "text", true
	}
	return demo.x, demo.y, "default", true
}
func (c *demoCap) Capture(d Display) (*Frame, bool, error) {
	demo.Lock()
	defer demo.Unlock()
	fill := func(r image.Rectangle, k color.RGBA) {
		draw.Draw(c.img, r, image.NewUniform(k), image.Point{}, draw.Src)
	}
	fill(c.img.Rect, color.RGBA{24, 60, 110, 255})
	fill(image.Rect(200, 120, 1500, 900), color.RGBA{245, 245, 245, 255})
	fill(image.Rect(200, 120, 1500, 160), color.RGBA{60, 60, 70, 255})
	for i := 0; i < 22; i++ {
		fill(image.Rect(240, 200+i*30, 500+(i*397)%900, 212+i*30), color.RGBA{70, 70, 80, 255})
	}
	fill(image.Rect(0, 1032, 1920, 1080), color.RGBA{20, 22, 30, 255})
	if os.Getenv("PULT_DEMO_MOVE") != "" { // движущийся объект для проверки видео
		x := int(time.Since(c.start).Milliseconds()/3) % 1700
		fill(image.Rect(x, 930, x+200, 1010), color.RGBA{255, 181, 71, 255})
	}
	for _, p := range demo.marks {
		fill(image.Rect(p.X-8, p.Y-8, p.X+8, p.Y+8), color.RGBA{230, 60, 60, 255})
	}
	for i := 0; i < len(c.f.Pix); i += 4 {
		c.f.Pix[i], c.f.Pix[i+1], c.f.Pix[i+2] = c.img.Pix[i+2], c.img.Pix[i+1], c.img.Pix[i]
	}
	return c.f, true, nil
}

type demoInput struct{}

func newInput() Input { return demoInput{} }

func ev(f string, a ...any) { log.Print("EV ", fmt.Sprintf(f, a...)) }

func (demoInput) Move(x, y int) {
	demo.Lock()
	demo.x, demo.y = x, y
	demo.Unlock()
}
func (demoInput) Button(b int, d bool) {
	demo.Lock()
	if d {
		demo.marks = append(demo.marks, image.Pt(demo.x, demo.y))
	}
	ev("btn %d %v @%d,%d", b, d, demo.x, demo.y)
	demo.Unlock()
}
func (demoInput) Wheel(dx, dy int)      { ev("wheel %d %d", dx, dy) }
func (demoInput) Key(vk uint16, d bool) { ev("key %02X %v", vk, d) }
func (demoInput) Text(s string)         { ev("text %q", s) }
func (demoInput) SetClipboard(s string) error {
	demo.clip = s
	ev("clip %q", s)
	return nil
}
func (demoInput) GetClipboard() (string, error) { return demo.clip, nil }
func (demoInput) Lock()                         { ev("lock") }
func (demoInput) CtrlAltDel()                   { ev("cad") }

func main() {
	dir, _ := os.MkdirTemp("", "pult")
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	cfg, err := loadConfig(dir)
	if err != nil {
		log.Fatal(err)
	}
	cfg.FilesDir = dir + "/files"
	if cfg.Hash == "" {
		cfg.setPassword("demo-password")
	}
	s := &Server{cfg: cfg, in: newInput(), newCap: newCapturer}
	s.peers.run = func(...string) ([]byte, error) {
		return []byte(`{"Self":{"HostName":"RABOTA","DNSName":"rabota.demo.ts.net.","OS":"windows"},"Peer":{"a":{"HostName":"DOM","DNSName":"dom.demo.ts.net.","OS":"windows","Online":true},"b":{"HostName":"SERVER","DNSName":"server.demo.ts.net.","OS":"windows"}}}`), nil
	}
	s.peers.probe = func(string) bool { return true }
	p := os.Getenv("PULT_DEMO_PORT")
	if p == "" {
		p = port
	}
	log.Fatal(http.ListenAndServe("127.0.0.1:"+p, s.handler()))
}
