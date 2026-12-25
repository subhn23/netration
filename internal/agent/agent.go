// Package agent exposes the firewall over a Unix socket, so that only a small
// process needs network administration rights.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"netration/internal/dhcp"
	"netration/internal/events"
	"netration/internal/firewall"
)

// DHCP is the DHCP server as the agent controls it.
type DHCP interface {
	Apply(ctx context.Context, c dhcp.Config) error
	Status(ctx context.Context) (dhcp.Status, error)
	Filter(ctx context.Context, lists [][]string) error
}

// Handler serves the fixed set of commands the web process may run.
func Handler(fw firewall.Firewall, server DHCP, buffer *events.Buffer) http.Handler {
	mux := http.NewServeMux()
	change := func(apply func(context.Context, firewall.Client, bool) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req allowRequest
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			c, err := firewall.Normalize(req.Client)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := apply(r.Context(), c, req.Internet); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("POST /allow", change(fw.Allow))
	mux.HandleFunc("POST /revoke", change(func(ctx context.Context, c firewall.Client, _ bool) error {
		return fw.Revoke(ctx, c)
	}))
	mux.HandleFunc("PUT /local", func(w http.ResponseWriter, r *http.Request) {
		var networks []string
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&networks); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		networks, err := firewall.ParseNetworks(networks)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := fw.SetLocal(r.Context(), networks); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(buffer.Drain())
	})
	mux.HandleFunc("PUT /dhcp", func(w http.ResponseWriter, r *http.Request) {
		var c dhcp.Config
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&c); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := server.Apply(r.Context(), c); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /filters", func(w http.ResponseWriter, r *http.Request) {
		var lists [][]string
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&lists); err != nil || len(lists) > firewall.MaxFilters {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := server.Filter(r.Context(), lists); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /dhcp", func(w http.ResponseWriter, r *http.Request) {
		st, err := server.Status(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("POST /shape", func(w http.ResponseWriter, r *http.Request) {
		var req shapeRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		c, err := firewall.Normalize(req.Client)
		if err != nil || req.Limit.Class < 1 || req.Limit.Class > firewall.MaxClass || req.Limit.Filter < 0 || req.Limit.Filter > firewall.MaxFilters {
			http.Error(w, "bad client or class", http.StatusBadRequest)
			return
		}
		if err := fw.Shape(r.Context(), c, req.Limit); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /counters", func(w http.ResponseWriter, r *http.Request) {
		counters, err := fw.Counters(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(counters)
	})
	return mux
}

type allowRequest struct {
	firewall.Client
	Internet bool `json:"internet"`
}

type shapeRequest struct {
	Client firewall.Client `json:"client"`
	Limit  firewall.Limit  `json:"limit"`
}

// Client implements firewall.Firewall by calling the agent.
type Client struct{ http *http.Client }

var _ firewall.Firewall = (*Client)(nil)

func NewClient(socket string) *Client {
	return &Client{&http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}},
	}}
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, body)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("agent: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return fmt.Errorf("agent: %s: %s", res.Status, bytes.TrimSpace(msg))
	}
	if out != nil {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return nil
}

func (c *Client) Allow(ctx context.Context, x firewall.Client, internet bool) error {
	return c.call(ctx, "POST", "/allow", allowRequest{x, internet}, nil)
}

func (c *Client) SetLocal(ctx context.Context, networks []string) error {
	return c.call(ctx, "PUT", "/local", networks, nil)
}

func (c *Client) Revoke(ctx context.Context, x firewall.Client) error {
	return c.call(ctx, "POST", "/revoke", x, nil)
}

func (c *Client) Shape(ctx context.Context, x firewall.Client, l firewall.Limit) error {
	return c.call(ctx, "POST", "/shape", shapeRequest{x, l}, nil)
}

// SetFilters sets the blocked domains of each filtering DNS server.
func (c *Client) SetFilters(ctx context.Context, lists [][]string) error {
	return c.call(ctx, "PUT", "/filters", lists, nil)
}

// Events collects what has happened since the last call.
func (c *Client) Events(ctx context.Context) (events.Batch, error) {
	var out events.Batch
	err := c.call(ctx, "POST", "/events", nil, &out)
	return out, err
}

func (c *Client) Apply(ctx context.Context, x dhcp.Config) error {
	return c.call(ctx, "PUT", "/dhcp", x, nil)
}

func (c *Client) Status(ctx context.Context) (dhcp.Status, error) {
	var out dhcp.Status
	err := c.call(ctx, "GET", "/dhcp", nil, &out)
	return out, err
}

func (c *Client) Counters(ctx context.Context) ([]firewall.Counter, error) {
	var out []firewall.Counter
	err := c.call(ctx, "GET", "/counters", nil, &out)
	return out, err
}
