package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/JamshidS/GPUddle/internal/proto"
)

func (c *Client) CreateJob(ctx context.Context, spec proto.JobSpec) (proto.Job, error) {
	var j proto.Job
	err := c.do(ctx, http.MethodPost, proto.JobsPath, spec, &j)
	return j, err
}

func (c *Client) Jobs(ctx context.Context) ([]proto.Job, error) {
	var js []proto.Job
	err := c.do(ctx, http.MethodGet, proto.JobsPath, nil, &js)
	return js, err
}

func (c *Client) Job(ctx context.Context, id string) (proto.Job, error) {
	var j proto.Job
	err := c.do(ctx, http.MethodGet, proto.JobsPath+"/"+url.PathEscape(id), nil, &j)
	return j, err
}

// DeleteJob stops a job if it still runs and removes its files.
func (c *Client) DeleteJob(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, proto.JobsPath+"/"+url.PathEscape(id), nil, nil)
}

// UploadInput sends the input archive, which puts the job in the queue.
func (c *Client) UploadInput(ctx context.Context, id, file string) error {
	return c.upload(ctx, proto.JobsPath+"/"+url.PathEscape(id)+"/input", file)
}

func (c *Client) DownloadInput(ctx context.Context, id, file string) error {
	return c.download(ctx, proto.JobsPath+"/"+url.PathEscape(id)+"/input", file)
}

func (c *Client) DownloadOutput(ctx context.Context, id, name, file string) error {
	return c.download(ctx, proto.JobsPath+"/"+url.PathEscape(id)+"/output/"+escape(name), file)
}

// Claim asks for work; ok is false when there is none.
func (c *Client) Claim(ctx context.Context, req proto.ClaimRequest) (cl proto.Claim, ok bool, err error) {
	err = c.do(ctx, http.MethodPost, proto.ClaimPath, req, &cl)
	return cl, err == nil && cl.ID != "", err
}

func (c *Client) Ping(ctx context.Context, claim string, p proto.Ping) error {
	return c.do(ctx, http.MethodPost, proto.ClaimsPath+"/"+claim+"/ping", p, nil)
}

func (c *Client) Finish(ctx context.Context, claim string, r proto.Result) error {
	return c.do(ctx, http.MethodPost, proto.ClaimsPath+"/"+claim+"/finish", r, nil)
}

// UploadOutput sends a result of the unit-th frame of the chunk, counted from
// 0, or of proto.WholeChunk.
func (c *Client) UploadOutput(ctx context.Context, claim, name string, unit int, file string) error {
	return c.upload(ctx, fmt.Sprintf("%s/%s/output/%s?unit=%d", proto.ClaimsPath, claim, escape(name), unit), file)
}

func escape(name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (c *Client) transfer(ctx context.Context, method, path string, body io.Reader, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "https://"+c.cfg.Addr+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	resp, err := c.files.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &StatusError{resp.StatusCode, strings.TrimSpace(string(b))}
	}
	return resp, nil
}

func (c *Client) upload(ctx context.Context, path, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	resp, err := c.transfer(ctx, http.MethodPut, path, f, st.Size())
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// download writes to a temporary name first, so file is never half written.
func (c *Client) download(ctx context.Context, path, file string) error {
	resp, err := c.transfer(ctx, http.MethodGet, path, nil, 0)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := file + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
