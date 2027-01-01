package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/JamshidS/GPUddle/internal/proto"
	"github.com/JamshidS/GPUddle/internal/tunnel"
)

// DialWorker opens a stream to the worker that holds a part of a model job.
func (c *Client) DialWorker(ctx context.Context, jobID string, chunk int) (io.ReadWriteCloser, error) {
	conn, err := c.tunnel(ctx, fmt.Sprintf("%s/%s/tunnel/%d", proto.JobsPath, url.PathEscape(jobID), chunk))
	if err == nil && conn == nil {
		err = errors.New("coordinator opened no tunnel")
	}
	return conn, err
}

// AcceptTunnel waits for the next stream to this worker. It returns nil when
// none came for a while.
func (c *Client) AcceptTunnel(ctx context.Context, claim string) (io.ReadWriteCloser, error) {
	return c.tunnel(ctx, proto.ClaimsPath+"/"+claim+"/tunnel")
}

func (c *Client) tunnel(ctx context.Context, path string) (io.ReadWriteCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+c.cfg.Addr+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", tunnel.Protocol)
	resp, err := c.files.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		if conn, ok := resp.Body.(io.ReadWriteCloser); ok {
			return conn, nil
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return nil, &StatusError{resp.StatusCode, strings.TrimSpace(string(b))}
}
