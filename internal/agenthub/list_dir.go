package agenthub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/store"
)

// ListDir asks a connected Agent for a read-only listing of one absolute
// directory path and waits for the correlated response or timeout/disconnect.
func (h *Hub) ListDir(ctx context.Context, agentID, path string, includeFiles bool) (*agentproto.ListDirResponsePayload, error) {
	if h == nil {
		return nil, ErrAgentOffline
	}
	if ctx == nil {
		ctx = context.Background()
	}
	agentID = strings.TrimSpace(agentID)
	if h.cfg.Store != nil {
		agent, err := h.cfg.Store.GetAgentByID(ctx, agentID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, fmt.Errorf("%w: %w", ErrAgentOffline, ErrAgentRevoked)
			}
			return nil, err
		}
		if agent.Revoked() {
			return nil, fmt.Errorf("%w: %w", ErrAgentOffline, ErrAgentRevoked)
		}
	}

	reqID, err := newListDirReqID()
	if err != nil {
		return nil, err
	}
	frame, err := agentproto.NewFrame(agentproto.FrameListDirRequest, agentproto.ListDirRequestPayload{
		ReqID:        reqID,
		Path:         path,
		IncludeFiles: includeFiles,
	})
	if err != nil {
		return nil, err
	}

	timeout := h.cfg.ListDirTimeout
	if timeout <= 0 {
		timeout = DefaultListDirTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn := h.activeConnection(agentID)
	if conn == nil {
		return nil, ErrAgentOffline
	}
	if err := conn.waitReady(reqCtx); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrListDirTimeout
		}
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, ErrAgentOffline
	}

	pending := &pendingListDir{
		conn: conn,
		ch:   make(chan agentproto.ListDirResponsePayload, 1),
	}
	h.mu.Lock()
	if h.closed || h.conns[agentID] != conn {
		h.mu.Unlock()
		return nil, ErrAgentOffline
	}
	if h.listDirPending == nil {
		h.listDirPending = make(map[string]*pendingListDir)
	}
	h.listDirPending[reqID] = pending
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		if h.listDirPending[reqID] == pending {
			delete(h.listDirPending, reqID)
		}
		h.mu.Unlock()
	}()

	// Always write with the connection-scoped context so a per-request timeout
	// or cancellation never tears down the shared Agent WebSocket.
	if err := conn.writeFrame(conn.ctx, frame); err != nil {
		return nil, ErrAgentOffline
	}

	select {
	case resp, ok := <-pending.ch:
		if !ok {
			return nil, ErrAgentOffline
		}
		return &resp, nil
	case <-conn.ctx.Done():
		return nil, ErrAgentOffline
	case <-reqCtx.Done():
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return nil, ErrListDirTimeout
		}
		return nil, reqCtx.Err()
	}
}

func (h *Hub) handleListDirResponse(conn *connection, payload agentproto.ListDirResponsePayload) {
	reqID := strings.TrimSpace(payload.ReqID)
	if reqID == "" {
		return
	}
	h.mu.Lock()
	pending := h.listDirPending[reqID]
	if pending == nil || pending.conn != conn {
		h.mu.Unlock()
		return
	}
	delete(h.listDirPending, reqID)
	h.mu.Unlock()
	pending.ch <- payload
}

func newListDirReqID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("agenthub: generate list dir req_id: %w", err)
	}
	return "ld-" + hex.EncodeToString(raw[:]), nil
}
