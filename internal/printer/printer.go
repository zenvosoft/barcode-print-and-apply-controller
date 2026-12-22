// Package printer talks to label printers over a raw TCP connection, usually
// port 9100, and reads the ZPL host status.
package printer

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Status is the answer to ~HS, reduced to what stops a line.
type Status struct {
	PaperOut  bool
	RibbonOut bool
	HeadOpen  bool
	Paused    bool
	Full      bool // the receive buffer is full
	Hot       bool
	Waiting   int // formats in the receive buffer
}

// Problem names the first reason why the printer cannot print, or "".
func (s Status) Problem() string {
	switch {
	case s.HeadOpen:
		return "The print head is open."
	case s.PaperOut:
		return "The printer is out of labels."
	case s.RibbonOut:
		return "The printer is out of ribbon."
	case s.Hot:
		return "The print head is too hot."
	case s.Paused:
		return "The printer is paused."
	case s.Full:
		return "The memory of the printer is full."
	}
	return ""
}

// parseStatus reads the first two of the three strings that ~HS returns:
// aaa,b,c,dddd,eee,f,g,h,iii,j,k,l and mmm,n,o,p,q,r,s,t,uuuuuuuu,v,www.
func parseStatus(first, second string) (Status, error) {
	a, b := strings.Split(clean(first), ","), strings.Split(clean(second), ",")
	if len(a) < 12 || len(b) < 4 {
		return Status{}, fmt.Errorf("the status answer of the printer is not understood")
	}
	on := func(parts []string, i int) bool { return strings.TrimSpace(parts[i]) == "1" }
	s := Status{PaperOut: on(a, 1), Paused: on(a, 2), Full: on(a, 5), Hot: on(a, 11), HeadOpen: on(b, 2), RibbonOut: on(b, 3)}
	s.Waiting, _ = strconv.Atoi(strings.TrimSpace(a[4]))
	return s, nil
}

func clean(s string) string { return strings.Trim(s, "\x02\x03\r\n ") }

func ask(c net.Conn) (Status, error) {
	if _, err := c.Write([]byte("~HS\r\n")); err != nil {
		return Status{}, fmt.Errorf("the status request could not be sent")
	}
	r := bufio.NewReaderSize(c, 512)
	var lines [3]string
	for i := range lines {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return Status{}, fmt.Errorf("the printer did not answer the status request")
		}
		lines[i] = string(line)
	}
	return parseStatus(lines[0], lines[1])
}

func dial(address string, timeout time.Duration) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return nil, fmt.Errorf("no connection to %s", address)
	}
	if err := c.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Read asks a printer for its status.
func Read(address string, timeout time.Duration) (Status, error) {
	c, err := dial(address, timeout)
	if err != nil {
		return Status{}, err
	}
	defer c.Close()
	return ask(c)
}

// Send transmits one label. With check, the status is read first and a
// printer that cannot print gets no data. sent tells whether the label may
// have reached the printer.
func Send(address, zpl string, check bool, timeout time.Duration) (sent bool, err error) {
	c, err := dial(address, timeout)
	if err != nil {
		return false, err
	}
	defer c.Close()
	if check {
		s, err := ask(c)
		if err != nil {
			return false, err
		}
		if p := s.Problem(); p != "" {
			return false, fmt.Errorf("%s", strings.TrimSuffix(p, "."))
		}
	}
	if _, err := c.Write([]byte(zpl)); err != nil {
		return true, fmt.Errorf("the connection broke while the label was sent")
	}
	return true, nil
}
