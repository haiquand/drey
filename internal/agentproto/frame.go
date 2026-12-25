// Package agentproto defines the versioned JSON control-plane frame protocol
// shared by drey-server and drey-agent.
//
// The package is intentionally pure Go standard library: it has no HTTP,
// WebSocket, storage or core-domain dependencies so both the server and the
// isolated agent binary can import it without violating the architecture
// boundaries enforced by `make check-arch`.
package agentproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// ProtocolVersion is the only frame protocol version understood by this
// package. Frames carrying any other version are rejected.
const ProtocolVersion = 1

// FrameType identifies the kind of control-plane frame carried in the
// versioned envelope.
type FrameType string

const (
	// FrameHello is sent by an Agent immediately after connecting.
	FrameHello FrameType = "hello"
	// FrameHelloAck acknowledges a hello frame from the server.
	FrameHelloAck FrameType = "hello_ack"
	// FramePing is a keepalive probe.
	FramePing FrameType = "ping"
	// FramePong answers a ping frame.
	FramePong FrameType = "pong"
	// FrameRunDispatch asks an Agent to execute a run.
	FrameRunDispatch FrameType = "run.dispatch"
	// FrameRunCancel asks an Agent to cancel an in-flight run.
	FrameRunCancel FrameType = "run.cancel"
	// FrameRunEvent streams a run event from an Agent to the server.
	FrameRunEvent FrameType = "run.event"
	// FrameRunResult reports the terminal outcome of a run.
	FrameRunResult FrameType = "run.result"
	// FrameListDirRequest asks an Agent for a read-only directory listing.
	FrameListDirRequest FrameType = "fs.list_dir"
	// FrameListDirResponse returns the result of a FrameListDirRequest.
	FrameListDirResponse FrameType = "fs.list_dir.result"
)

// Convenience aliases with an explicit FrameType prefix for callers that
// prefer the longer naming style.
const (
	FrameTypeHello           = FrameHello
	FrameTypeHelloAck        = FrameHelloAck
	FrameTypePing            = FramePing
	FrameTypePong            = FramePong
	FrameTypeRunDispatch     = FrameRunDispatch
	FrameTypeRunCancel       = FrameRunCancel
	FrameTypeRunEvent        = FrameRunEvent
	FrameTypeRunResult       = FrameRunResult
	FrameTypeListDirRequest  = FrameListDirRequest
	FrameTypeListDirResponse = FrameListDirResponse
)

// Frame is the versioned JSON envelope exchanged over the control plane:
//
//	{ "v": 1, "type": "...", "id": "optional", "ts": "RFC3339", "payload": {} }
type Frame struct {
	Version   int             `json:"v"`
	Type      FrameType       `json:"type"`
	ID        string          `json:"id,omitempty"`
	Timestamp time.Time       `json:"ts"`
	Payload   json.RawMessage `json:"payload"`
}

// validator is implemented by every payload type so malformed frames are
// rejected before they leave Encode/NewFrame or after Decode.
type validator interface {
	Validate() error
}

// NewFrame builds a validated frame of type typ with payload serialized into
// the envelope. A nil payload is encoded as an empty JSON object.
func NewFrame(typ FrameType, payload any) (*Frame, error) {
	if payload == nil {
		payload = struct{}{}
	}
	if v, ok := payload.(validator); ok {
		if err := v.Validate(); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("agentproto: encode %s payload: %w", typ, err)
	}
	frame := &Frame{
		Version:   ProtocolVersion,
		Type:      typ,
		Timestamp: time.Now().UTC(),
		Payload:   raw,
	}
	if err := frame.Validate(); err != nil {
		return nil, err
	}
	if err := validateFramePayload(frame); err != nil {
		return nil, err
	}
	return frame, nil
}

// Encode validates frame and serializes it to JSON. It never logs or includes
// payload contents in error messages.
func Encode(frame *Frame) ([]byte, error) {
	if frame == nil {
		return nil, errors.New("agentproto: nil frame")
	}
	if err := frame.Validate(); err != nil {
		return nil, err
	}
	if err := validateFramePayload(frame); err != nil {
		return nil, err
	}
	data, err := json.Marshal(frame)
	if err != nil {
		return nil, fmt.Errorf("agentproto: encode frame: %w", err)
	}
	return data, nil
}

// Decode parses and strictly validates one JSON frame. Unsupported protocol
// versions, unknown frame types, trailing JSON values, malformed payloads and
// missing payload fields are all rejected.
func Decode(data []byte) (*Frame, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("agentproto: empty frame")
	}
	var frame Frame
	if err := decodeStrict(data, &frame); err != nil {
		return nil, fmt.Errorf("agentproto: decode frame: %w", err)
	}
	if err := frame.Validate(); err != nil {
		return nil, err
	}
	if err := validateFramePayload(&frame); err != nil {
		return nil, err
	}
	return &frame, nil
}

// Validate checks the envelope fields and that the payload is a JSON object.
func (f *Frame) Validate() error {
	if f == nil {
		return errors.New("agentproto: nil frame")
	}
	if f.Version != ProtocolVersion {
		return fmt.Errorf("agentproto: unsupported protocol version %d (want %d)", f.Version, ProtocolVersion)
	}
	if f.Type == "" {
		return errors.New("agentproto: missing frame type")
	}
	if !f.Type.Valid() {
		return fmt.Errorf("agentproto: unknown frame type %q", f.Type)
	}
	if f.Timestamp.IsZero() {
		return errors.New("agentproto: missing frame timestamp")
	}
	if len(f.Payload) == 0 {
		return errors.New("agentproto: missing frame payload")
	}
	trimmed := bytes.TrimSpace(f.Payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("agentproto: frame payload must be a JSON object")
	}
	if !json.Valid(trimmed) {
		return errors.New("agentproto: frame payload is not valid JSON")
	}
	return nil
}

// Valid reports whether t is one of the defined frame types.
func (t FrameType) Valid() bool {
	switch t {
	case FrameHello, FrameHelloAck, FramePing, FramePong,
		FrameRunDispatch, FrameRunCancel, FrameRunEvent, FrameRunResult,
		FrameListDirRequest, FrameListDirResponse:
		return true
	}
	return false
}

// DecodePayload decodes frame.Payload into T, validating both the expected
// frame type and every required field of the payload.
func DecodePayload[T any](frame *Frame) (T, error) {
	var zero T
	if frame == nil {
		return zero, errors.New("agentproto: nil frame")
	}
	if err := frame.Validate(); err != nil {
		return zero, err
	}
	if want, ok := frameTypeForPayload(zero); ok && frame.Type != want {
		return zero, fmt.Errorf("agentproto: cannot decode %s frame as %T", frame.Type, zero)
	}
	out, err := decodePayloadStrict[T](frame.Payload)
	if err != nil {
		return zero, err
	}
	return out, nil
}

func validateFramePayload(frame *Frame) error {
	switch frame.Type {
	case FrameHello:
		_, err := decodePayloadStrict[HelloPayload](frame.Payload)
		return err
	case FrameHelloAck:
		_, err := decodePayloadStrict[HelloAckPayload](frame.Payload)
		return err
	case FramePing:
		_, err := decodePayloadStrict[PingPayload](frame.Payload)
		return err
	case FramePong:
		_, err := decodePayloadStrict[PongPayload](frame.Payload)
		return err
	case FrameRunDispatch:
		_, err := decodePayloadStrict[RunDispatchPayload](frame.Payload)
		return err
	case FrameRunCancel:
		_, err := decodePayloadStrict[RunCancelPayload](frame.Payload)
		return err
	case FrameRunEvent:
		_, err := decodePayloadStrict[RunEventPayload](frame.Payload)
		return err
	case FrameRunResult:
		_, err := decodePayloadStrict[RunResultPayload](frame.Payload)
		return err
	case FrameListDirRequest:
		_, err := decodePayloadStrict[ListDirRequestPayload](frame.Payload)
		return err
	case FrameListDirResponse:
		_, err := decodePayloadStrict[ListDirResponsePayload](frame.Payload)
		return err
	default:
		return fmt.Errorf("agentproto: unknown frame type %q", frame.Type)
	}
}

func frameTypeForPayload(payload any) (FrameType, bool) {
	switch payload.(type) {
	case HelloPayload:
		return FrameHello, true
	case HelloAckPayload:
		return FrameHelloAck, true
	case PingPayload:
		return FramePing, true
	case PongPayload:
		return FramePong, true
	case RunDispatchPayload:
		return FrameRunDispatch, true
	case RunCancelPayload:
		return FrameRunCancel, true
	case RunEventPayload:
		return FrameRunEvent, true
	case RunResultPayload:
		return FrameRunResult, true
	case ListDirRequestPayload:
		return FrameListDirRequest, true
	case ListDirResponsePayload:
		return FrameListDirResponse, true
	}
	return "", false
}

func decodePayloadStrict[T any](raw json.RawMessage) (T, error) {
	var out T
	if err := validatePayloadRaw(raw); err != nil {
		var zero T
		return zero, err
	}
	if err := decodeStrict(raw, &out); err != nil {
		var zero T
		return zero, fmt.Errorf("agentproto: decode %T payload: %w", out, err)
	}
	if v, ok := any(&out).(validator); ok {
		if err := v.Validate(); err != nil {
			var zero T
			return zero, err
		}
	} else if v, ok := any(out).(validator); ok {
		if err := v.Validate(); err != nil {
			var zero T
			return zero, err
		}
	}
	return out, nil
}

func validatePayloadRaw(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("agentproto: missing frame payload")
	}
	if trimmed[0] != '{' {
		return errors.New("agentproto: frame payload must be a JSON object")
	}
	if !json.Valid(trimmed) {
		return errors.New("agentproto: frame payload is not valid JSON")
	}
	return nil
}

// decodeStrict decodes exactly one JSON value, rejecting unknown fields and
// trailing JSON values or garbage.
func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return fmt.Errorf("trailing JSON data: %w", err)
	}
	return nil
}
