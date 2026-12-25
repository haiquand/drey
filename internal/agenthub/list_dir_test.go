package agenthub

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/store"
)

func TestHubListDirConcurrentCorrelation(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	const n = 6
	done := make(chan struct{})
	go func() {
		defer close(done)
		reqs := make([]agentproto.ListDirRequestPayload, 0, n)
		for range n {
			frame := env.read(conn, 2*time.Second)
			if frame.Type != agentproto.FrameListDirRequest {
				t.Errorf("frame type = %q, want fs.list_dir", frame.Type)
				return
			}
			req, err := agentproto.DecodePayload[agentproto.ListDirRequestPayload](frame)
			if err != nil {
				t.Errorf("decode fs.list_dir: %v", err)
				return
			}
			reqs = append(reqs, req)
		}
		// Reply in reverse order to prove correlation uses req_id rather than FIFO.
		for i := len(reqs) - 1; i >= 0; i-- {
			req := reqs[i]
			env.write(conn, agentproto.FrameListDirResponse, agentproto.ListDirResponsePayload{
				ReqID: req.ReqID,
				Path:  req.Path,
				Entries: []agentproto.DirEntry{
					{Name: "child-of-" + req.Path, Path: req.Path + "/child", IsDir: true},
				},
			})
		}
	}()

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			wantPath := fmt.Sprintf("/data/%d", idx)
			resp, err := env.hub.ListDir(context.Background(), env.agent.ID, wantPath, false)
			if err != nil {
				errs <- err
				return
			}
			if resp.Path != wantPath || len(resp.Entries) != 1 || resp.Entries[0].Name != "child-of-"+wantPath {
				errs <- fmt.Errorf("got mismatched response %+v for %s", resp, wantPath)
			}
		}(i)
	}
	wg.Wait()
	<-done
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ListDir error: %v", err)
	}
}

func TestHubListDirTimeoutDoesNotDropConnectionAndRejectsSpoof(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t, func(cfg *Config) {
		cfg.ListDirTimeout = 120 * time.Millisecond
	})
	otherAgent, otherToken, err := env.store.CreateAgent(context.Background(), store.CreateAgentParams{Name: "other-agent"})
	if err != nil {
		t.Fatal(err)
	}
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()
	otherConn := env.dial(otherToken)
	defer otherConn.CloseNow()
	env.write(otherConn, agentproto.FrameHello, agentproto.HelloPayload{
		Hostname: "other", OS: "linux", Arch: "amd64", Version: "1.0.0",
		Capabilities: []string{"restic.backup"},
	})
	if ack := env.read(otherConn, 2*time.Second); ack.Type != agentproto.FrameHelloAck {
		t.Fatalf("other ack = %q", ack.Type)
	}
	_ = otherAgent

	errCh := make(chan error, 1)
	go func() {
		_, err := env.hub.ListDir(context.Background(), env.agent.ID, "/slow", false)
		errCh <- err
	}()
	frame := env.read(conn, 2*time.Second)
	req, err := agentproto.DecodePayload[agentproto.ListDirRequestPayload](frame)
	if err != nil {
		t.Fatal(err)
	}
	// A response from a different agent connection with the same req_id must be ignored.
	env.write(otherConn, agentproto.FrameListDirResponse, agentproto.ListDirResponsePayload{
		ReqID: req.ReqID, Path: "/spoofed",
	})

	if got := <-errCh; !errors.Is(got, ErrListDirTimeout) {
		t.Fatalf("ListDir timeout error = %v, want ErrListDirTimeout", got)
	}
	if !env.hub.IsOnline(env.agent.ID) {
		t.Fatal("ListDir timeout disconnected the shared agent WebSocket")
	}
}

func TestHubListDirDisconnectAndOffline(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t, func(cfg *Config) {
		cfg.ListDirTimeout = 5 * time.Second
	})
	if _, err := env.hub.ListDir(context.Background(), env.agent.ID, "/", false); !errors.Is(err, ErrAgentOffline) {
		t.Fatalf("offline ListDir error = %v, want ErrAgentOffline", err)
	}

	conn := env.connectAgent(env.token)
	errCh := make(chan error, 1)
	go func() {
		_, err := env.hub.ListDir(context.Background(), env.agent.ID, "/disconnect", false)
		errCh <- err
	}()
	_ = env.read(conn, 2*time.Second)
	_ = conn.CloseNow()

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrAgentOffline) {
			t.Fatalf("disconnect ListDir error = %v, want ErrAgentOffline", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ListDir hung after agent disconnect")
	}
}
