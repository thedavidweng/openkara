package phone

import (
	"bufio"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// tlsRecordHandshake is the first byte of every TLS connection.
const tlsRecordHandshake = 0x16

// sniffingListener serves TLS and plain HTTP on one port. Each connection is
// classified by its first byte on its own goroutine, so a silent client
// cannot stall Accept for everyone else.
type sniffingListener struct {
	net.Listener
	config *tls.Config
	ready  chan net.Conn
	done   chan struct{}
	err    error
	once   sync.Once
}

func newSniffingListener(listener net.Listener, config *tls.Config) *sniffingListener {
	l := &sniffingListener{Listener: listener, config: config, ready: make(chan net.Conn), done: make(chan struct{})}
	go l.acceptLoop()
	return l
}

func (l *sniffingListener) acceptLoop() {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			l.once.Do(func() {
				l.err = err
				close(l.done)
			})
			return
		}
		go l.classify(conn)
	}
}

func (l *sniffingListener) classify(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	reader := bufio.NewReader(conn)
	first, err := reader.Peek(1)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		_ = conn.Close()
		return
	}
	var classified net.Conn = &peekedConn{Conn: conn, reader: reader}
	if first[0] == tlsRecordHandshake {
		classified = tls.Server(classified, l.config)
	}
	select {
	case l.ready <- classified:
	case <-l.done:
		_ = conn.Close()
	}
}

func (l *sniffingListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.ready:
		return conn, nil
	case <-l.done:
		return nil, l.err
	}
}

type peekedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
