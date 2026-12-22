package printer

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestStatusAnswer(t *testing.T) {
	lines := strings.Split(answer(Status{PaperOut: true, HeadOpen: true, Waiting: 7}), "\n")
	s, err := parseStatus(lines[0], lines[1])
	if err != nil || !s.PaperOut || !s.HeadOpen || s.RibbonOut || s.Paused || s.Waiting != 7 {
		t.Error(s, err)
	}
	if _, err := parseStatus("x", "y"); err == nil {
		t.Error("nonsense accepted")
	}
}

func TestSend(t *testing.T) {
	p, err := StartPractice(0)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if sent, err := Send(p.Address(), "^XA^FDone^FS^XZ", true, time.Second); err != nil || !sent {
		t.Fatal(sent, err)
	}
	p.Set(Status{PaperOut: true})
	if sent, err := Send(p.Address(), "^XA^FDtwo^FS^XZ", true, time.Second); err == nil || sent {
		t.Error("a label was sent to an empty printer")
	}
	if _, err := Send(p.Address(), "^XA^FDtwo^FS^XZ", false, time.Second); err != nil {
		t.Error(err)
	}
	for i := 0; ; i++ {
		if _, labels, n := p.Snapshot(); n == 2 && labels[0].Body == "^XA^FDtwo^FS^XZ" {
			break
		}
		if i > 100 {
			t.Fatal("labels did not arrive")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0") // accepts, but never answers
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := Read(ln.Addr().String(), 100*time.Millisecond); err == nil {
		t.Error("silence accepted")
	}
}
