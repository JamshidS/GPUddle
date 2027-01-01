// Package client talks to the coordinator over TLS with a pinned certificate.
package client

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/JamshidS/GPUddle/internal/config"
	"github.com/JamshidS/GPUddle/internal/proto"
)

type Client struct {
	cfg  config.Client
	http *http.Client
	// files has no total timeout: transfers may take minutes.
	files *http.Client
}

// StatusError is a reply other than 2xx.
type StatusError struct {
	Code int
	Msg  string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("coordinator: %d %s: %s", e.Code, http.StatusText(e.Code), e.Msg)
}

// IsStatus reports whether err is a coordinator reply with this code.
func IsStatus(err error, code int) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == code
}

func New(cfg config.Client) *Client {
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		// The certificate is self-signed; trust comes from the pinned
		// fingerprint in the join code, checked below on every connection.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			got := config.Fingerprint(cs.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare([]byte(got), []byte(cfg.Fingerprint)) != 1 {
				return errors.New("coordinator certificate does not match the join code")
			}
			return nil
		},
	}
	tr := &http.Transport{TLSClientConfig: tlsCfg, TLSHandshakeTimeout: 10 * time.Second}
	return &Client{
		cfg:   cfg,
		http:  &http.Client{Timeout: 10 * time.Second, Transport: tr},
		files: &http.Client{Transport: tr},
	}
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+c.cfg.Addr+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Reading to EOF lets the connection be reused.
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &StatusError{resp.StatusCode, strings.TrimSpace(string(b))}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.Unmarshal(b, out)
}

func (c *Client) Heartbeat(ctx context.Context, hb proto.Heartbeat) error {
	return c.do(ctx, http.MethodPost, proto.HeartbeatPath, hb, nil)
}

func (c *Client) Nodes(ctx context.Context) ([]proto.Node, error) {
	var nodes []proto.Node
	err := c.do(ctx, http.MethodGet, proto.NodesPath, nil, &nodes)
	return nodes, err
}
