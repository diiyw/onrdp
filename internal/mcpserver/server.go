// Package mcpserver exposes the app's saved sessions over MCP Streamable HTTP.
package mcpserver

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"image"
	"image/png"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"onrdp/internal/sshclient"
)

const Path = "/mcp"

type Host struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Group    string `json:"group,omitempty"`
	Port     int    `json:"port,omitempty"`
}

type HostArgs struct {
	HostID string `json:"host_id" jsonschema:"ID returned by list_hosts"`
}

type KeyboardArgs struct {
	HostID string   `json:"host_id" jsonschema:"ID returned by list_hosts"`
	Text   string   `json:"text,omitempty" jsonschema:"Text to type. Supply either text or keys"`
	Keys   []string `json:"keys,omitempty" jsonschema:"A key or a chord such as [Ctrl, Alt, Delete]. Supply either text or keys"`
}

type ClickArgs struct {
	HostID string `json:"host_id" jsonschema:"ID returned by list_hosts"`
	X      int    `json:"x" jsonschema:"Horizontal pixel coordinate measured from the left edge of the screenshot"`
	Y      int    `json:"y" jsonschema:"Vertical pixel coordinate measured from the top edge of the screenshot"`
	Button string `json:"button,omitempty" jsonschema:"left (default), right, or middle"`
}

type SSHCommandArgs struct {
	HostID  string `json:"host_id" jsonschema:"ID of a connected SSH host from list_hosts"`
	Command string `json:"command" jsonschema:"Non-interactive command to execute on the SSH host"`
}

type Connection struct {
	HostID string `json:"host_id"`
	State  string `json:"state"`
}

type Backend interface {
	Hosts() []Host
	Connect(context.Context, string) (Connection, error)
	Keyboard(context.Context, KeyboardArgs) error
	Click(context.Context, ClickArgs) error
	Screenshot(context.Context, string) (*image.NRGBA, error)
	ExecuteSSH(context.Context, SSHCommandArgs) (sshclient.CommandResult, error)
}

func handler(version, token string, backend Backend) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "onrdp", Version: version}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "list_hosts", Description: "List saved OnRDP hosts and their IDs."},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, map[string][]Host, error) {
			return nil, map[string][]Host{"hosts": backend.Hosts()}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "connect_host", Description: "Open an OnRDP session for a saved host. Connection proceeds asynchronously."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args HostArgs) (*mcp.CallToolResult, Connection, error) {
			status, err := backend.Connect(ctx, args.HostID)
			return nil, status, err
		})
	type sent struct {
		Sent bool `json:"sent"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "send_keyboard", Description: "Type text or press a key combination in a connected host."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args KeyboardArgs) (*mcp.CallToolResult, sent, error) {
			if (args.Text == "") == (len(args.Keys) == 0) {
				return nil, sent{}, errors.New("supply either text or keys")
			}
			if len(args.Keys) > 5 || len(args.Text) > 4096 {
				return nil, sent{}, errors.New("supply up to 5 keys or 4096 bytes of text")
			}
			err := backend.Keyboard(ctx, args)
			return nil, sent{Sent: err == nil}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "click_mouse", Description: "Click a connected host at a pixel coordinate in its screenshot."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args ClickArgs) (*mcp.CallToolResult, sent, error) {
			err := backend.Click(ctx, args)
			return nil, sent{Sent: err == nil}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "take_screenshot", Description: "Capture the current screen of a connected host as a PNG."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args HostArgs) (*mcp.CallToolResult, any, error) {
			frame, err := backend.Screenshot(ctx, args.HostID)
			if err != nil {
				return nil, nil, err
			}
			var pngData bytes.Buffer
			encoder := png.Encoder{CompressionLevel: png.BestSpeed}
			if err := encoder.Encode(&pngData, frame); err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.ImageContent{Data: pngData.Bytes(), MIMEType: "image/png"},
			}}, nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "execute_ssh_command", Description: "Run a non-interactive command on a connected SSH host and return stdout, stderr, and its exit code."},
		func(ctx context.Context, _ *mcp.CallToolRequest, args SSHCommandArgs) (*mcp.CallToolResult, sshclient.CommandResult, error) {
			if strings.TrimSpace(args.Command) == "" {
				return nil, sshclient.CommandResult{}, errors.New("command must not be empty")
			}
			// Leave time to write the result before the HTTP write deadline.
			ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			result, err := backend.ExecuteSSH(ctx, args)
			return nil, result, err
		})

	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 64 << 10, PropagateRequestCancellation: true,
		})
	slots := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != Path {
			http.NotFound(w, r)
			return
		}
		// This endpoint serves native MCP clients. Reject browser origins.
		if len(r.Header.Values("Origin")) != 0 || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "origin is not allowed", http.StatusForbidden)
			return
		}
		scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if token == "" || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(value), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "valid MCP access token required", http.StatusUnauthorized)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "MCP server is busy", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		transport.ServeHTTP(w, r)
	})
}

type Server struct {
	listener net.Listener
	http     *http.Server
	cancel   context.CancelFunc
}

// Serve takes ownership of an already bound listener.
func Serve(listener net.Listener, version, token string, backend Backend) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{
		Handler:           handler(version, token, backend),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		if err := server.Serve(listener); err != nil && ctx.Err() == nil {
			log.Printf("MCP server: %v", err)
		}
	}()
	return &Server{listener: listener, http: server, cancel: cancel}
}

func (s *Server) Close() {
	s.cancel()
	_ = s.http.Close()
	_ = s.listener.Close()
}
