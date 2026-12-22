package printer

import (
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	keepLabels = 12
	maxFormat  = 1 << 20
	maxClients = 16
)

// Received is a label the practice printer took.
type Received struct {
	At   time.Time
	Body string
}

// Practice is a printer without paper: it accepts connections like a label
// printer, answers ~HS and keeps the last labels. It serves to try a line,
// templates and disturbances before a real printer is connected.
type Practice struct {
	listener net.Listener
	mu       sync.Mutex
	status   Status
	labels   []Received
	count    int
	clients  map[net.Conn]bool
	closed   bool
}

// StartPractice listens on this computer only.
func StartPractice(port int) (*Practice, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	p := &Practice{listener: ln, clients: map[net.Conn]bool{}}
	go p.accept()
	return p, nil
}

// Address is where the practice printer listens.
func (p *Practice) Address() string { return p.listener.Addr().String() }

// Close stops the practice printer.
func (p *Practice) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for c := range p.clients {
		_ = c.Close()
	}
	_ = p.listener.Close()
}

// Set changes the disturbances that the next status answer reports.
func (p *Practice) Set(s Status) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status = s
}

// Snapshot returns the status, the labels received with the newest first, and
// how many there were since the start.
func (p *Practice) Snapshot() (Status, []Received, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Received, 0, len(p.labels))
	for i := len(p.labels) - 1; i >= 0; i-- {
		out = append(out, p.labels[i])
	}
	return p.status, out, p.count
}

func (p *Practice) accept() {
	for {
		c, err := p.listener.Accept()
		if err != nil {
			p.mu.Lock()
			closed := p.closed
			p.mu.Unlock()
			if closed {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		p.mu.Lock()
		if p.closed || len(p.clients) >= maxClients {
			p.mu.Unlock()
			_ = c.Close()
			continue
		}
		p.clients[c] = true
		p.mu.Unlock()
		go p.serve(c)
	}
}

func (p *Practice) serve(c net.Conn) {
	defer func() {
		_ = c.Close()
		p.mu.Lock()
		delete(p.clients, c)
		p.mu.Unlock()
	}()
	var pending string
	buffer := make([]byte, 4096)
	for {
		if err := c.SetDeadline(time.Now().Add(time.Minute)); err != nil {
			return
		}
		n, err := c.Read(buffer)
		pending += string(buffer[:n])
		pending = p.take(c, pending)
		if err != nil || len(pending) > maxFormat {
			return
		}
	}
}

// take handles every complete command in the text and returns the rest.
func (p *Practice) take(w io.Writer, text string) string {
	for {
		ask, end := strings.Index(text, "~HS"), strings.Index(text, "^XZ")
		switch {
		case ask >= 0 && (end < 0 || ask < end):
			p.mu.Lock()
			s := p.status
			p.mu.Unlock()
			_, _ = io.WriteString(w, answer(s))
			text = text[:ask] + text[ask+3:]
		case end >= 0:
			body := text[:end+3]
			if from := strings.Index(body, "^XA"); from >= 0 {
				p.mu.Lock()
				p.count++
				p.labels = append(p.labels, Received{At: time.Now().UTC(), Body: body[from:]})
				if len(p.labels) > keepLabels {
					p.labels = append([]Received(nil), p.labels[1:]...)
				}
				p.mu.Unlock()
			}
			text = text[end+3:]
		default:
			return text
		}
	}
}

func answer(s Status) string {
	bit := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	return fmt.Sprintf("\x02030,%d,%d,1245,%03d,%d,0,0,000,0,0,%d\x03\r\n", bit(s.PaperOut), bit(s.Paused), s.Waiting, bit(s.Full), bit(s.Hot)) +
		fmt.Sprintf("\x02000,0,%d,%d,1,2,4,0,00000000,1,000\x03\r\n", bit(s.HeadOpen), bit(s.RibbonOut)) +
		"\x021234,0\x03\r\n"
}
