package main

import "time"

// rate подбирает скорость потока по времени доставки кадров: если кадры
// копятся в очереди сети, скорость падает, если нет, понемногу растёт.
type rate struct {
	bps, lo, hi int
	base        time.Duration // задержка сети без очереди
	next        time.Duration // минимум за текущее окно
	window      time.Time
	down, up    time.Time
	bytes       int // отправлено с последнего повышения
}

func newRate() *rate { return &rate{bps: 5_000_000, lo: 300_000, hi: 25_000_000} }

func (r *rate) limits(mode string) {
	r.lo, r.hi = 300_000, 25_000_000
	switch mode {
	case "sharp":
		r.lo = 6_000_000
	case "save":
		r.hi = 1_200_000
	}
	r.bps = min(max(r.bps, r.lo), r.hi)
}

func (r *rate) ack(rtt time.Duration, size int, key bool, now time.Time) {
	if r.base == 0 {
		r.base, r.next, r.window, r.up = rtt, rtt, now, now
	}
	r.base, r.next = min(r.base, rtt), min(r.next, rtt)
	if now.Sub(r.window) > 20*time.Second { // сеть могла смениться
		r.base, r.next, r.window = r.next, rtt, now
	}
	r.bytes += size
	queue := rtt - r.base
	lim := 150 * time.Millisecond
	if key { // ключевой кадр большой и всегда идёт дольше
		lim = 700 * time.Millisecond
	}
	switch {
	case queue > lim:
		if now.Sub(r.down) > r.base+300*time.Millisecond {
			k := 0.7
			if queue > 4*lim {
				k = 0.45
			}
			r.bps = max(int(float64(r.bps)*k), r.lo)
			r.down, r.up, r.bytes = now, now, 0
		}
	case queue < 60*time.Millisecond && now.Sub(r.up) > 400*time.Millisecond && now.Sub(r.down) > 1500*time.Millisecond:
		// Повышаем, только если поток действительно упирался в предел.
		if float64(r.bytes)*8/now.Sub(r.up).Seconds() > float64(r.bps)*0.5 {
			r.bps = min(r.bps*115/100, r.hi)
		}
		r.up, r.bytes = now, 0
	}
}

func (r *rate) fps(mode string) int {
	switch {
	case mode == "save" || r.bps < 700_000:
		return 15
	case r.bps < 2_500_000:
		return 30
	}
	return 60
}

// window: сколько кадров может быть в пути одновременно.
func (r *rate) inflight(fps int) int {
	return min(3+int(r.base.Seconds()*float64(fps)*1.3), 20)
}
