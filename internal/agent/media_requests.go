package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"strconv"
	"time"

	"iglo/internal/requests"
)

type MediaRequest struct {
	VMID   int              `json:"vmid"`
	Search *requests.Search `json:"search,omitempty"`
	Add    *requests.Add    `json:"add,omitempty"`
}

func (in MediaRequest) body(action string) (any, bool) {
	if in.VMID < 100 || in.VMID > 999999999 {
		return nil, false
	}
	switch action {
	case "search":
		return in.Search, in.Add == nil && in.Search != nil && in.Search.Validate() == nil
	case "add":
		return in.Add, in.Search == nil && in.Add != nil && in.Add.Validate() == nil
	case "list":
		return nil, in.Add == nil && in.Search == nil
	}
	return nil, false
}

func RegisterMediaRequests(mux *http.ServeMux, run func(context.Context, string, int, any) (any, error)) {
	for _, action := range []string{"search", "add", "list"} {
		mux.HandleFunc("POST /v1/apps/media/requests/"+action, func(w http.ResponseWriter, r *http.Request) {
			var in MediaRequest
			if requests.Decode(http.MaxBytesReader(w, r.Body, requests.BodyLimit), &in) != nil {
				http.Error(w, "invalid media request", http.StatusBadRequest)
				return
			}
			body, valid := in.body(action)
			if !valid {
				http.Error(w, "invalid media request", http.StatusBadRequest)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
			defer cancel()
			out, err := run(ctx, action, in.VMID, body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(out)
		})
	}
}

func guestMediaRequest(ctx context.Context, action string, vmid int, body any) (any, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, errors.New("invalid media request")
	}
	command := exec.CommandContext(ctx, "pct", "exec", strconv.Itoa(vmid), "--", "/usr/local/bin/iglo-arr", "requests", action)
	command.Stdin = bytes.NewReader(data)
	raw, err := command.Output()
	if err != nil {
		return nil, errors.New("media request command failed. Check that the media stack is updated and running")
	}
	var out any = new([]requests.Title)
	if action == "add" {
		out = new(requests.AddResult)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, errors.New("invalid media request response")
	}
	return out, nil
}

func (c *Client) SearchMediaRequests(ctx context.Context, vmid int, in requests.Search) ([]requests.Title, error) {
	var out []requests.Title
	err := c.do(ctx, http.MethodPost, "/v1/apps/media/requests/search", MediaRequest{VMID: vmid, Search: &in}, &out)
	return out, err
}

func (c *Client) AddMediaRequest(ctx context.Context, vmid int, in requests.Add) (requests.AddResult, error) {
	var out requests.AddResult
	err := c.do(ctx, http.MethodPost, "/v1/apps/media/requests/add", MediaRequest{VMID: vmid, Add: &in}, &out)
	return out, err
}

func (c *Client) ListMediaRequests(ctx context.Context, vmid int) ([]requests.Title, error) {
	var out []requests.Title
	err := c.do(ctx, http.MethodPost, "/v1/apps/media/requests/list", MediaRequest{VMID: vmid}, &out)
	return out, err
}
