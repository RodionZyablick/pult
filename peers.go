package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Peer — компьютер в сети Tailscale, на котором может стоять Пульт.
type Peer struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Online bool   `json:"online"`
	Pult   bool   `json:"pult"`
	Self   bool   `json:"self"`
}

type peers struct {
	mu    sync.Mutex
	at    time.Time
	last  []Peer
	run   func(args ...string) ([]byte, error)
	probe func(url string) bool
}

type tsNode struct {
	HostName, DNSName, OS string
	Online                bool
}

func parsePeers(b []byte) ([]Peer, error) {
	var st struct {
		Self *tsNode
		Peer map[string]*tsNode
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	out := []Peer{}
	add := func(n *tsNode, self bool) {
		if n == nil || n.OS != "windows" || !strings.HasSuffix(n.DNSName, ".ts.net.") {
			return
		}
		out = append(out, Peer{Name: n.HostName, URL: "https://" + strings.TrimSuffix(n.DNSName, ".") + "/", Online: n.Online || self, Pult: self, Self: self})
	}
	add(st.Self, true)
	for _, n := range st.Peer {
		add(n, false)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Self != out[j].Self {
			return out[i].Self
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (p *peers) list() []Peer {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last != nil && time.Since(p.at) < 10*time.Second {
		return p.last
	}
	b, err := p.run("status", "--json")
	if err != nil {
		return []Peer{}
	}
	ps, err := parsePeers(b)
	if err != nil {
		return []Peer{}
	}
	var wg sync.WaitGroup
	for i := range ps {
		if ps[i].Online && !ps[i].Self {
			wg.Add(1)
			go func() { defer wg.Done(); ps[i].Pult = p.probe(ps[i].URL) }()
		}
	}
	wg.Wait()
	p.last, p.at = ps, time.Now()
	return ps
}

func runTool(path string) func(args ...string) ([]byte, error) {
	return func(args ...string) ([]byte, error) {
		ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		return exec.CommandContext(ctx, path, args...).Output()
	}
}

func probePult(url string) bool {
	c := http.Client{Timeout: 2500 * time.Millisecond}
	r, err := c.Get(url + "api/ping")
	if err != nil {
		return false
	}
	defer r.Body.Close()
	var q struct{ App string }
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&q) == nil && q.App == "pult"
}
