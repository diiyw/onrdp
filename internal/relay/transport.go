// Package relay carries OnRDP host catalogs and interactive sessions over TLS.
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
	"sync"
	"time"

	"onrdp/internal/i18n"
)

const (
	DefaultPort      = 8766
	protocol         = "onrdp-relay/1"
	handshakeTimeout = 10 * time.Second
	MaxPacket        = 2 << 20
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
	Token  [32]byte
	HostID string
}

type response struct {
	Catalog Catalog
	Error   string
}

type Conn struct {
	net.Conn
	reader  *bufio.Reader
	writer  *bufio.Writer
	writeMu sync.Mutex
}

func newConn(conn net.Conn) *Conn {
	return &Conn{Conn: conn, reader: bufio.NewReader(conn), writer: bufio.NewWriter(conn)}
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
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.SetWriteDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return err
	}
	header := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	if _, err := c.writer.Write(header); err != nil {
		return err
	}
	if _, err := c.writer.Write(data); err != nil {
		return err
	}
	return c.writer.Flush()
}

func (c *Conn) Receive(v any, limit int) error {
	var header [4]byte
	if _, err := io.ReadFull(c.reader, header[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > uint32(limit) || n > MaxPacket {
		return errPacket
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(c.reader, data); err != nil {
		return err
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
	listener net.Listener
	ctx      context.Context
	cancel   context.CancelFunc
}

type Service struct {
	List func() Catalog
	// Prepare resolves the host before the server acknowledges the request.
	// The returned function owns the session until it finishes.
	Prepare func(string) (func(context.Context, *Conn), bool)
}

func Serve(listener net.Listener, id Identity, service Service) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	config := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{protocol}, Certificates: []tls.Certificate{id.certificate}}
	s := &Server{listener: listener, ctx: ctx, cancel: cancel}
	go s.serve(config, id.token, service)
	return s
}

func (s *Server) Close() {
	s.cancel()
	_ = s.listener.Close()
}

func (s *Server) serve(config *tls.Config, token [32]byte, service Service) {
	// Bound concurrent TLS handshakes separately from running sessions.
	handshakes := make(chan struct{}, 16)
	sessions := make(chan struct{}, 16)
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		select {
		case handshakes <- struct{}{}:
			go s.handle(newConn(tls.Server(conn, config)), handshakes, sessions, token, service)
		default:
			_ = conn.Close()
		}
	}
}

func (s *Server) handle(c *Conn, handshakes, sessions chan struct{}, token [32]byte, service Service) {
	defer c.Close()
	stop := context.AfterFunc(s.ctx, func() { c.Close() })
	defer stop()

	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	var req request
	tlsConn := c.Conn.(*tls.Conn)
	err := tlsConn.HandshakeContext(s.ctx)
	if err == nil && tlsConn.ConnectionState().NegotiatedProtocol == protocol {
		err = c.Receive(&req, 4096)
	}
	<-handshakes
	if err != nil || tlsConn.ConnectionState().NegotiatedProtocol != protocol {
		return
	}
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
	_ = c.SetReadDeadline(time.Time{})
	run(s.ctx, c)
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
	conn, reply, err := p.open(ctx, "")
	if conn != nil {
		conn.Close()
	}
	return reply.Catalog, err
}

func (p Peer) Open(ctx context.Context, id string) (*Conn, error) {
	if id == "" {
		return nil, ErrHost
	}
	c, _, err := p.open(ctx, id)
	return c, err
}

func (p Peer) open(ctx context.Context, id string) (*Conn, response, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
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
	dialer := tls.Dialer{Config: config}
	raw, err := dialer.DialContext(ctx, "tcp", p.Address)
	if err != nil {
		if errors.Is(err, ErrKey) {
			return nil, response{}, ErrKey
		}
		return nil, response{}, ErrConnection
	}
	conn := newConn(raw)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	var reply response
	if err := conn.Send(request{Token: [32]byte(p.key[32:]), HostID: id}); err != nil {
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
	_ = conn.SetDeadline(time.Time{})
	ok = true
	return conn, reply, nil
}
