package rdpclient

import (
	"bufio"
	"context"
	"errors"
	"image"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"onrdp/internal/audio"
)

const vncTimeout = 10 * time.Second

type vncSession struct {
	owner  *Client
	ctx    context.Context
	cancel context.CancelFunc

	inputMu sync.Mutex
	active  *vncConnection

	// The receive worker owns writes. Flush reads under the owner's paintMu.
	compression vncCompression
	frame       *image.RGBA
}

type vncReader struct {
	io.Reader
	owner *Client
}

func (r vncReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	r.owner.received.Add(uint64(n))
	return n, err
}

type vncConnection struct {
	net.Conn
	reader         *bufio.Reader
	writeMu        sync.Mutex
	outgoing       chan []byte
	updateRequests chan vncUpdateRequest
	writerDone     chan struct{}
	clipboard      bool
	pixelFormat    vncPixelFormat
	audio          *audio.Stream
	audioEnabled   bool

	// Input state is guarded by the session's inputMu and reset on reconnect.
	keys     map[Key]uint32
	capsLock bool
	buttons  byte
}

type vncUpdateRequest struct {
	width, height int
	incremental   bool
}

func newVNCSession(owner *Client) *vncSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &vncSession{owner: owner, ctx: ctx, cancel: cancel}
}

func (s *vncSession) Close() error {
	s.cancel()
	return nil
}

func (s *vncSession) run(cfg Config) {
	defer s.cancel()
	if cfg.Port == 0 {
		cfg.Port = 5900
	}
	delay := time.Second
	everConnected := false
	for s.ctx.Err() == nil {
		connected, err := s.attempt(cfg)
		everConnected = everConnected || connected
		var networkError net.Error
		retryable := errors.As(err, &networkError) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)

		c := s.owner
		c.mu.Lock()
		if c.rdp != s || c.closed {
			c.mu.Unlock()
			return
		}
		retry := cfg.Reconnect && everConnected && retryable
		c.err = err
		c.pending, c.hasPending = "", false
		c.audioAvailable = false
		if retry {
			c.state = StateConnecting
		} else {
			c.state = StateClosed
			c.rdp = nil
		}
		c.mu.Unlock()
		c.notify()
		if !retry {
			return
		}

		if connected {
			delay = time.Second
		}
		timer := time.NewTimer(delay)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
	}
}

func (s *vncSession) attempt(cfg Config) (bool, error) {
	dialer := net.Dialer{Timeout: vncTimeout}
	endpoint := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	var socket net.Conn
	var err error
	if cfg.Dial != nil {
		socket, err = cfg.Dial(s.ctx, endpoint)
	} else {
		socket, err = dialer.DialContext(s.ctx, "tcp", endpoint)
	}
	if err != nil {
		return false, err
	}
	stop := context.AfterFunc(s.ctx, func() { _ = socket.Close() })
	defer stop()
	defer socket.Close()
	conn := &vncConnection{
		Conn: socket, reader: bufio.NewReaderSize(vncReader{socket, s.owner}, 32*1024),
		outgoing: make(chan []byte, 256), keys: make(map[Key]uint32), clipboard: cfg.Clipboard,
		pixelFormat: vncFormatForQuality(cfg.Quality),
		audio:       cfg.Audio.Open(),
		writerDone:  make(chan struct{}),
	}
	defer conn.audio.Close()
	var updateInterval time.Duration
	if rate := min(cfg.VNCUpdateRate, MaxVNCUpdateRate); rate > 0 {
		updateInterval = time.Second / time.Duration(rate)
		conn.updateRequests = make(chan vncUpdateRequest)
	}
	if err := socket.SetDeadline(time.Now().Add(vncTimeout)); err != nil {
		return false, err
	}
	width, height, err := conn.initialize(cfg.Password, cfg.VNCPreferRaw)
	if err != nil {
		return false, err
	}
	if err := conn.requestUpdate(width, height, false); err != nil {
		return false, err
	}
	lastRequest := time.Now()
	if err := socket.SetDeadline(time.Time{}); err != nil {
		return false, err
	}

	go conn.writeLoop(lastRequest, updateInterval)
	s.inputMu.Lock()
	s.active = conn
	s.inputMu.Unlock()
	defer func() {
		s.inputMu.Lock()
		s.active = nil
		close(conn.outgoing)
		s.inputMu.Unlock()
		_ = socket.Close()
		<-conn.writerDone
	}()
	s.resizeFrame(width, height)
	defer s.compression.close()
	return true, s.receive(conn)
}

// Pace framebuffer requests while continuing to send input and clipboard messages.
func (c *vncConnection) writeLoop(lastRequest time.Time, updateInterval time.Duration) {
	defer close(c.writerDone)
	defer c.Close()

	var pending vncUpdateRequest
	var updateDue <-chan time.Time
	for {
		select {
		case message, ok := <-c.outgoing:
			if !ok || c.writeMessage(message) != nil {
				return
			}
		case request := <-c.updateRequests:
			if updateDue == nil {
				updateDue = time.After(time.Until(lastRequest.Add(updateInterval)))
			} else {
				// Preserve a full refresh if the server sends another update after resizing.
				request.incremental = request.incremental && pending.incremental
			}
			pending = request
		case <-updateDue:
			updateDue = nil
			if err := c.requestUpdate(pending.width, pending.height, pending.incremental); err != nil {
				return
			}
			lastRequest = time.Now()
		}
	}
}

func (c *vncConnection) writeMessage(message []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.SetWriteDeadline(time.Now().Add(vncTimeout)); err != nil {
		return err
	}
	_, err := c.Write(message)
	return err
}

// enqueue is called with inputMu held. Disconnect on overflow so a lost
// release cannot leave a key or button held on the server.
func (c *vncConnection) enqueue(message []byte) {
	select {
	case c.outgoing <- message:
	default:
		_ = c.Close()
	}
}

func (s *vncSession) resizeFrame(width, height int) {
	c := s.owner
	frame := image.NewRGBA(image.Rect(0, 0, width, height))
	c.paintMu.Lock()
	s.frame = frame
	c.mu.Lock()
	if c.rdp == s && !c.closed {
		c.width, c.height = width, height
		c.generation++
		c.full = true
		c.dirty = c.dirty[:0]
		c.state, c.err = StateConnected, nil
	}
	c.mu.Unlock()
	c.paintMu.Unlock()
	c.notify()
}

func (s *vncSession) changed(rect Rect, encoding int32) {
	c := s.owner
	c.mu.Lock()
	if c.rdp == s && !c.closed {
		switch encoding {
		case rfbRaw:
			c.codec = "Raw"
		case rfbCopyRect:
			c.codec = "CopyRect"
		case rfbHextile:
			c.codec = "Hextile"
		case rfbTight:
			c.codec = "Tight"
		case rfbZRLE:
			c.codec = "ZRLE"
		}
		c.decoder = "software"
		c.addDirtyLocked(rect)
	}
	c.mu.Unlock()
}

func (s *vncSession) FramebufferDims() (int, int) {
	return s.frame.Rect.Dx(), s.frame.Rect.Dy()
}

func (s *vncSession) FramebufferRegion(dst []byte, x, y, width, height int) bool {
	rect := image.Rect(x, y, x+width, y+height)
	if rect.Empty() || !rect.In(s.frame.Rect) || len(dst) < width*height*4 {
		return false
	}
	for row := range height {
		src := s.frame.PixOffset(x, y+row)
		copy(dst[row*width*4:(row+1)*width*4], s.frame.Pix[src:src+width*4])
	}
	return true
}

// VNC sessions follow the server's desktop size. The local surface scales it.
func (*vncSession) ResizeDesktop(int, int) {}
