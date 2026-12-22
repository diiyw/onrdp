// Package relay carries OnRDP host catalogs and interactive sessions over QUIC.
package relay

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"onrdp/internal/audio"
	"onrdp/internal/i18n"
)

const (
	DefaultPort      = 8766
	protocol         = "onrdp-relay/2"
	handshakeTimeout = 10 * time.Second
	writeTimeout     = 15 * time.Second
	MaxPacket        = 2 << 20
	// Only desktop clients opting in can receive binary records. JSON
	// lengths never set the four high bits. Each record uses at most one flag.
	audioFlag = 1 << 28
	hevcFlag  = 1 << 29
	tileFlag  = 1 << 30
	h264Flag  = 1 << 31
	maxVideo  = 32 << 20
)

var (
	errPacket     = errors.New("invalid OnRDP relay packet")
	ErrConnection = i18n.NewError("无法连接中转服务")
	ErrKey        = i18n.NewError("中转连接密钥无效")
	ErrHost       = i18n.NewError("此主机在中转服务上已不可用")
)

// Host is the catalog entry visible to clients. Connection secrets and local
// file paths are used exclusively by the machine that serves the catalog.
type Host struct {
	ID, Name, Protocol, Address, Group string
	Port, Width, Height                int
	Clipboard                          bool
}

type Catalog struct {
	Hosts  []Host
	Groups []string
}

type request struct {
	Audio           bool `json:",omitempty"`
	WindowsSessions bool `json:",omitempty"`
	BinaryTiles     bool `json:",omitempty"`
	HEVC            bool `json:",omitempty"`
	H264            bool `json:",omitempty"`
	JumpKeyPrompt   bool `json:",omitempty"`
	Token           [32]byte
	HostID          string
}

type response struct {
	Catalog Catalog
	Error   string
}

type Conn struct {
	audio           bool
	windowsSessions bool
	binaryTiles     bool
	hevc            bool
	h264            bool
	jumpKeyPrompt   bool
	raw             *quic.Conn
	stream          *quic.Stream
	reader          *bufio.Reader
	writer          *bufio.Writer
	writeMu         sync.Mutex
}

func newConn(raw *quic.Conn, stream *quic.Stream) *Conn {
	return &Conn{raw: raw, stream: stream, reader: bufio.NewReader(stream), writer: bufio.NewWriter(stream)}
}

// SupportsJumpKeyPrompt reports whether the requesting client can display the
// forwarding server's identity and return a separate trust decision.
func (c *Conn) SupportsJumpKeyPrompt() bool { return c.jumpKeyPrompt }

func (c *Conn) SupportsWindowsSessions() bool { return c.windowsSessions }

func (c *Conn) SupportsBinaryTiles() bool { return c.binaryTiles }

func (c *Conn) SupportsAudio() bool { return c.audio }

func (c *Conn) SupportsHEVC() bool { return c.hevc }

func (c *Conn) SupportsH264() bool { return c.h264 }

func (c *Conn) Close() {
	_ = c.raw.CloseWithError(0, "")
}

func (c *Conn) finish() {
	// Give the client time to read the final response and close the connection.
	// Closing a QUIC connection immediately can discard queued stream data.
	c.writeMu.Lock()
	err := c.stream.Close()
	c.writeMu.Unlock()
	if err != nil {
		return
	}
	timer := time.NewTimer(writeTimeout)
	defer timer.Stop()
	select {
	case <-c.raw.Context().Done():
	case <-timer.C:
	}
}

// Send serializes writers. Receive belongs to a single reader.
func (c *Conn) Send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data) > MaxPacket {
		return errPacket
	}
	return c.write(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data)
}

// Audio records contain only signed 16-bit stereo PCM at 48 kHz.
func (c *Conn) validAudio(n uint32) bool {
	return c.audio && n > 0 && n <= audio.MaxPacket && n%audio.FrameBytes == 0
}

func (c *Conn) SendAudio(pcm []byte) error {
	if len(pcm) > audio.MaxPacket || !c.validAudio(uint32(len(pcm))) {
		return errPacket
	}
	return c.write(binary.BigEndian.AppendUint32(nil, audioFlag|uint32(len(pcm))), pcm)
}

// SendH264 sends an access unit without JSON or base64 expansion.
func (c *Conn) SendH264(generation uint64, data []byte) error {
	return c.SendVideo(generation, data, false)
}

func (c *Conn) SendVideo(generation uint64, data []byte, hevc bool) error {
	flag, enabled := uint32(h264Flag), c.h264
	if hevc {
		flag, enabled = hevcFlag, c.hevc
	}
	if !enabled || len(data) == 0 || len(data) > maxVideo {
		return errPacket
	}
	var header [12]byte
	binary.BigEndian.PutUint32(header[:], flag|uint32(len(data)))
	binary.BigEndian.PutUint64(header[4:], generation)
	return c.write(header[:], data)
}

func (c *Conn) write(header, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.stream.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	if _, err := c.writer.Write(header); err != nil {
		return err
	}
	if _, err := c.writer.Write(data); err != nil {
		return err
	}
	return c.writer.Flush()
}

func (c *Conn) Receive(v any, limit int) error {
	return c.receive(v, limit, nil)
}

// ReceiveDesktop accepts normal updates from older relays and binary video
// for codecs negotiated when opening this session.
func (c *Conn) ReceiveDesktop(u *Update) error {
	*u = Update{}
	return c.receive(u, MaxPacket, u)
}

func (c *Conn) receive(v any, limit int, desktop *Update) error {
	var header [4]byte
	if _, err := io.ReadFull(c.reader, header[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n&audioFlag != 0 {
		n &^= audioFlag
		if desktop == nil || !c.validAudio(n) {
			return errPacket
		}
		desktop.WireBytes = uint64(n) + 4
		desktop.Audio = make([]byte, n)
		_, err := io.ReadFull(c.reader, desktop.Audio)
		return err
	}
	if n&tileFlag != 0 {
		if !c.binaryTiles || desktop == nil {
			return errPacket
		}
		return c.receiveTile(desktop, n&^tileFlag)
	}
	if n&(h264Flag|hevcFlag) != 0 {
		hevc := n&hevcFlag != 0
		flag, enabled := uint32(h264Flag), c.h264
		if hevc {
			flag, enabled = hevcFlag, c.hevc
		}
		n &^= flag
		if !enabled || desktop == nil || n == 0 || n > maxVideo {
			return errPacket
		}
		var generation [8]byte
		if _, err := io.ReadFull(c.reader, generation[:]); err != nil {
			return err
		}
		desktop.WireBytes = uint64(n) + 12
		desktop.Generation = binary.BigEndian.Uint64(generation[:])
		desktop.HEVC = hevc
		desktop.Video = make([]byte, n)
		_, err := io.ReadFull(c.reader, desktop.Video)
		return err
	}
	if n == 0 || n > uint32(limit) || n > MaxPacket {
		return errPacket
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(c.reader, data); err != nil {
		return err
	}
	if desktop != nil {
		desktop.WireBytes = uint64(n) + 4
	}
	return json.Unmarshal(data, v)
}

type Identity struct {
	certificate tls.Certificate
	pin, token  [32]byte
}

func NewSecret() string {
	var secret [64]byte
	rand.Read(secret[:])
	return base64.RawURLEncoding.EncodeToString(secret[:])
}

func IdentityFromSecret(secret string) (Identity, error) {
	raw, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(raw) != 64 {
		return Identity{}, ErrKey
	}
	defer clear(raw)
	private := ed25519.NewKeyFromSeed(raw[:32])
	public := private.Public().(ed25519.PublicKey)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		SubjectKeyId: public,
		DNSNames:     []string{"onrdp-relay"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		return Identity{}, err
	}
	return Identity{
		certificate: tls.Certificate{Certificate: [][]byte{cert}, PrivateKey: private},
		pin:         sha256.Sum256(public), token: [32]byte(raw[32:]),
	}, nil
}

func (id Identity) Key() string {
	var key [64]byte
	copy(key[:32], id.pin[:])
	copy(key[32:], id.token[:])
	return base64.RawURLEncoding.EncodeToString(key[:])
}

type Server struct {
	listener  *quic.Listener
	socket    net.PacketConn
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
}

type Service struct {
	List func() Catalog
	// Prepare resolves the host before the server acknowledges the request.
	// The returned function handles the session. The server closes the connection
	// after the client has had time to receive the final messages.
	Prepare func(string) (func(context.Context, *Conn), bool)
}

func Listen(address string, id Identity, service Service) (*Server, error) {
	socket, err := net.ListenPacket("udp", address)
	if err != nil {
		return nil, err
	}
	config := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{protocol}, Certificates: []tls.Certificate{id.certificate}}
	listener, err := quic.Listen(socket, config, quicConfig(1))
	if err != nil {
		_ = socket.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{listener: listener, socket: socket, cancel: cancel, done: make(chan struct{})}
	go s.serve(ctx, id.token, service)
	return s, nil
}

func quicConfig(incomingStreams int64) *quic.Config {
	return &quic.Config{
		MaxIdleTimeout:        45 * time.Second,
		KeepAlivePeriod:       10 * time.Second,
		MaxIncomingStreams:    incomingStreams,
		MaxIncomingUniStreams: -1,
	}
}

func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.cancel()
		<-s.done
		_ = s.listener.Close()
		_ = s.socket.Close()
	})
}

func (s *Server) serve(ctx context.Context, token [32]byte, service Service) {
	defer close(s.done)
	var closing sync.WaitGroup
	defer closing.Wait()

	// Keep capacity for catalog and setup requests even when all sessions are in use.
	connections := make(chan struct{}, 32)
	sessions := make(chan struct{}, 16)
	for ctx.Err() == nil {
		raw, err := s.listener.Accept(ctx)
		if err != nil {
			return
		}
		select {
		case connections <- struct{}{}:
			closing.Add(1)
			closeConn := func() {
				defer closing.Done()
				_ = raw.CloseWithError(0, "")
			}
			stop := context.AfterFunc(ctx, closeConn)
			go func() {
				defer func() {
					if stop() {
						closeConn()
					}
					<-connections
				}()
				s.handle(raw, sessions, token, service)
			}()
		default:
			_ = raw.CloseWithError(0, "")
		}
	}
}

func (s *Server) handle(raw *quic.Conn, sessions chan struct{}, token [32]byte, service Service) {
	ctx, cancel := context.WithTimeout(raw.Context(), handshakeTimeout)
	deadline, _ := ctx.Deadline()
	stream, err := raw.AcceptStream(ctx)
	cancel()
	if err != nil {
		return
	}
	c := newConn(raw, stream)
	_ = stream.SetReadDeadline(deadline)
	var req request
	if err := c.Receive(&req, 4096); err != nil {
		return
	}
	if raw.Context().Err() != nil {
		return
	}
	defer c.finish()
	if subtle.ConstantTimeCompare(token[:], req.Token[:]) != 1 {
		_ = c.Send(response{Error: "key"})
		return
	}
	if req.HostID == "" {
		_ = c.Send(response{Catalog: service.List()})
		return
	}
	run, ok := service.Prepare(req.HostID)
	if !ok {
		_ = c.Send(response{Error: "host"})
		return
	}
	select {
	case sessions <- struct{}{}:
		defer func() { <-sessions }()
	default:
		_ = c.Send(response{Error: "busy"})
		return
	}
	if err := c.Send(response{}); err != nil {
		return
	}
	_ = stream.SetReadDeadline(time.Time{})
	c.audio = req.Audio
	c.binaryTiles = req.BinaryTiles
	c.hevc = req.HEVC
	c.h264 = req.H264
	c.jumpKeyPrompt = req.JumpKeyPrompt
	c.windowsSessions = req.WindowsSessions
	run(raw.Context(), c)
}

type Peer struct {
	Address string
	key     [64]byte
}

func NewPeer(address, key string) (Peer, error) {
	raw, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil || len(raw) != 64 {
		return Peer{}, ErrKey
	}
	return Peer{Address: address, key: [64]byte(raw)}, nil
}

func (p Peer) List(ctx context.Context) (Catalog, error) {
	conn, reply, err := p.open(ctx, request{})
	if conn != nil {
		conn.Close()
	}
	return reply.Catalog, err
}

func (p Peer) Open(ctx context.Context, id string) (*Conn, error) {
	return p.openSession(ctx, request{HostID: id})
}

func (p Peer) OpenDesktop(ctx context.Context, id string, h264 bool) (*Conn, error) {
	return p.OpenVideo(ctx, id, h264, false)
}

func (p Peer) OpenVideo(ctx context.Context, id string, h264, hevc bool) (*Conn, error) {
	return p.openSession(ctx, request{HostID: id, H264: h264, HEVC: hevc, Audio: true, BinaryTiles: true, WindowsSessions: true})
}

func (p Peer) openSession(ctx context.Context, req request) (*Conn, error) {
	if req.HostID == "" {
		return nil, ErrHost
	}
	c, _, err := p.open(ctx, req)
	return c, err
}

func (p Peer) dial(ctx context.Context) (*quic.Conn, error) {
	host, port, err := net.SplitHostPort(p.Address)
	if err != nil || host == "" {
		return nil, ErrConnection
	}
	if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
		return nil, ErrConnection
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, ErrConnection
	}
	config := &tls.Config{
		MinVersion: tls.VersionTLS13, NextProtos: []string{protocol},
		// The connection key pins the relay's Ed25519 public key independently
		// of its IP address or the self-signed certificate's validity dates.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) != 1 || state.NegotiatedProtocol != protocol {
				return ErrKey
			}
			public, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			pin := sha256.Sum256(public)
			if !ok || subtle.ConstantTimeCompare(pin[:], p.key[:32]) != 1 {
				return ErrKey
			}
			return nil
		},
	}
	qconf := quicConfig(-1)
	deadline, _ := ctx.Deadline()
	for i, address := range addresses {
		if ctx.Err() != nil {
			break
		}
		// Leave time for the remaining addresses when a DNS result is unreachable.
		attempt, cancel := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(addresses)-i))
		raw, err := quic.DialAddr(attempt, net.JoinHostPort(address.String(), port), config, qconf)
		cancel()
		if err == nil {
			return raw, nil
		}
		if errors.Is(err, ErrKey) {
			return nil, ErrKey
		}
	}
	return nil, ErrConnection
}

func (p Peer) open(ctx context.Context, req request) (*Conn, response, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	raw, err := p.dial(ctx)
	if err != nil {
		return nil, response{}, err
	}
	closeConn := func() { _ = raw.CloseWithError(0, "") }
	stop := context.AfterFunc(ctx, closeConn)
	defer stop()
	ok := false
	defer func() {
		if !ok {
			closeConn()
		}
	}()
	stream, err := raw.OpenStreamSync(ctx)
	if err != nil {
		return nil, response{}, ErrConnection
	}
	conn := newConn(raw, stream)
	deadline, _ := ctx.Deadline()
	_ = stream.SetReadDeadline(deadline)
	var reply response
	req.Token, req.JumpKeyPrompt = [32]byte(p.key[32:]), true
	if err := conn.Send(req); err != nil {
		return nil, reply, ErrConnection
	}
	if err := conn.Receive(&reply, MaxPacket); err != nil {
		return nil, reply, ErrConnection
	}
	switch reply.Error {
	case "key":
		return nil, reply, ErrKey
	case "host":
		return nil, reply, ErrHost
	case "busy":
		return nil, reply, i18n.NewError("中转服务会话已满")
	case "":
	default:
		return nil, reply, ErrConnection
	}
	if !stop() || ctx.Err() != nil {
		return nil, reply, ErrConnection
	}
	_ = stream.SetReadDeadline(time.Time{})
	conn.audio = req.Audio
	conn.binaryTiles = req.BinaryTiles
	conn.hevc = req.HEVC
	conn.h264 = req.H264
	ok = true
	return conn, reply, nil
}
