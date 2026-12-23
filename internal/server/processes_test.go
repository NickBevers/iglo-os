package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"syscall"
	"testing"
	"time"

	"iglo/internal/agent"
	"iglo/internal/proxmox"
)

// guestsProxmox adds a VM and a stopped container to the fake Proxmox.
type guestsProxmox struct{ *fakeProxmox }

func (g guestsProxmox) Resources(ctx context.Context) ([]proxmox.Resource, error) {
	resources, _ := g.fakeProxmox.Resources(ctx)
	return append(resources,
		proxmox.Resource{ID: "qemu/109", Type: "qemu", Node: "pve", VMID: 109, Name: "windows", Status: "running"},
		proxmox.Resource{ID: "lxc/105", Type: "lxc", Node: "pve", VMID: 105, Name: "music", Status: "stopped"},
		proxmox.Resource{ID: "qemu/110", Type: "qemu", Node: "pve", VMID: 110, Name: "old-vm", Status: "stopped"},
	), nil
}

type fakeProcesses struct {
	err     error
	queries []agent.ProcessQuery
}

func (f *fakeProcesses) Processes(_ context.Context, query agent.ProcessQuery) (agent.ProcessList, error) {
	f.queries = append(f.queries, query)
	if f.err != nil {
		return agent.ProcessList{}, f.err
	}
	return agent.ProcessList{
		Target: query.Target, SampledAt: time.Unix(1_800_000_000, 0), WindowSeconds: 2, Count: 1,
		Processes: []agent.Process{{PID: 812, NSPID: 7, Name: "jellyfin", CPU: 0.5, RSSBytes: 1 << 30, Guest: 200, GuestType: "lxc"}},
	}, nil
}

func getProcesses(t *testing.T, err error, query string) (int, processesView, *fakeProcesses) {
	t.Helper()
	fake := &fakeProcesses{err: err}
	server, _ := newTestServerWithOptions(t, func(options *Options) {
		options.Proxmox = guestsProxmox{&fakeProxmox{}}
		options.Processes = fake
	})
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/api/processes?"+query, nil)
	request.AddCookie(login(t, server))
	response, requestErr := server.Client().Do(request)
	if requestErr != nil {
		t.Fatal(requestErr)
	}
	defer response.Body.Close()
	var view processesView
	if response.StatusCode == http.StatusOK {
		if err := json.NewDecoder(response.Body).Decode(&view); err != nil {
			t.Fatal(err)
		}
	}
	return response.StatusCode, view, fake
}

func TestProcessesOfTheHostAndAContainer(t *testing.T) {
	status, view, fake := getProcesses(t, nil, "target=host&sort=memory")
	if status != http.StatusOK || !view.Available || view.Target != "host" || len(view.Processes) != 1 {
		t.Fatalf("host: %d %+v", status, view)
	}
	if q := fake.queries[0]; q.Target != 0 || q.Sort != "memory" || q.Limit != 25 {
		t.Errorf("asked the agent %+v", q)
	}

	status, view, fake = getProcesses(t, nil, "target=200")
	if status != http.StatusOK || !view.Available || view.Target != "200" || fake.queries[0].Target != 200 || fake.queries[0].Sort != "cpu" {
		t.Fatalf("container: %d %+v %+v", status, view, fake.queries)
	}
}

func TestProcessesSaysWhyThereAreNone(t *testing.T) {
	for _, test := range []struct {
		query  string
		err    error
		reason string
	}{
		{"target=109", nil, processesVM},
		{"target=105", nil, processesStopped},
		{"target=110", nil, processesStopped},
		{"target=404", nil, processesMissing},
		{"target=host", fmt.Errorf("%w: 404", agent.ErrProcessesUnsupported), processesAgentOld},
		{"target=200", fmt.Errorf("host agent: %w", syscall.ECONNREFUSED), processesAgentOffline},
	} {
		status, view, fake := getProcesses(t, test.err, test.query)
		if status != http.StatusOK || view.Available || view.Reason != test.reason || view.Processes == nil {
			t.Errorf("%s: %d %+v", test.query, status, view)
		}
		// A VM or a stopped container is answered without the agent.
		if test.err == nil && len(fake.queries) != 0 {
			t.Errorf("%s: asked the agent", test.query)
		}
	}
}

func TestProcessesRefusesBadQueries(t *testing.T) {
	for _, query := range []string{"target=", "target=abc", "target=-1", "target=0200", "target=host&sort=disk"} {
		if status, _, _ := getProcesses(t, nil, query); status != http.StatusBadRequest {
			t.Errorf("%s: %d", query, status)
		}
	}
	if status, _, _ := getProcesses(t, errors.New("boom"), "target=host"); status != http.StatusBadGateway {
		t.Errorf("agent error: %d", status)
	}
}

func TestProcessesNeedsASession(t *testing.T) {
	server, _ := newTestServerWithOptions(t, func(options *Options) { options.Processes = &fakeProcesses{} })
	response, err := server.Client().Get(server.URL + "/api/processes?target=host")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("got %d", response.StatusCode)
	}
}
