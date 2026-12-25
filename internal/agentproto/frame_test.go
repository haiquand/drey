package agentproto

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func validFrames(t *testing.T) []struct {
	name    string
	typ     FrameType
	payload any
} {
	t.Helper()
	return []struct {
		name    string
		typ     FrameType
		payload any
	}{
		{
			name: "hello",
			typ:  FrameHello,
			payload: HelloPayload{
				Hostname:     "backup-host",
				OS:           "linux",
				Arch:         "amd64",
				Version:      "0.1.0",
				Capabilities: []string{"restic.backup"},
			},
		},
		{
			name: "hello_ack",
			typ:  FrameHelloAck,
			payload: HelloAckPayload{
				AgentID:              "agent-1",
				AgentName:            "prod-agent",
				HeartbeatIntervalSec: 30,
				ServerVersion:        "0.1.0",
			},
		},
		{name: "ping-empty", typ: FramePing, payload: PingPayload{}},
		{name: "ping-nonce", typ: FramePing, payload: PingPayload{Nonce: "abc123"}},
		{name: "pong-empty", typ: FramePong, payload: PongPayload{}},
		{name: "pong-nonce", typ: FramePong, payload: PongPayload{Nonce: "abc123"}},
		{
			name: "run.dispatch",
			typ:  FrameRunDispatch,
			payload: RunDispatchPayload{
				RunID:          "run-1",
				Operation:      "backup",
				RepoURL:        "/rest/prod/",
				RepoAuth:       &RepoAuth{Username: "agent", Token: "drey_ep_secret"},
				ResticPassword: "restic-secret",
				Sources:        []string{"/data", "/srv/app"},
				Excludes:       []string{"*.tmp"},
				Tags:           []string{"remote"},
			},
		},
		{
			name: "run.cancel",
			typ:  FrameRunCancel,
			payload: RunCancelPayload{
				RunID:  "run-1",
				Reason: "user requested",
			},
		},
		{
			name: "run.event",
			typ:  FrameRunEvent,
			payload: RunEventPayload{
				RunID:      "run-1",
				Type:       "run.progress",
				Timestamp:  time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
				Repository: "prod",
				Operation:  "backup",
				Message:    "backing up",
				Level:      "info",
				Progress: &Progress{
					PercentDone:  0.5,
					TotalFiles:   10,
					FilesDone:    5,
					CurrentFiles: []string{"/data/a"},
				},
				Summary: &BackupSummary{
					FilesNew:   5,
					SnapshotID: "snap-1",
				},
				SnapshotID: "snap-1",
				Status:     "running",
				Warnings:   []Warning{{Message: "unreadable file", Item: "/data/x"}},
			},
		},
		{
			name: "run.result",
			typ:  FrameRunResult,
			payload: RunResultPayload{
				RunID:      "run-1",
				Status:     "completed",
				ExitCode:   0,
				SnapshotID: "snap-1",
				Summary:    json.RawMessage(`{"files_new":5}`),
				Output:     "sanitized restic output",
			},
		},
		{
			name: "fs.list_dir",
			typ:  FrameListDirRequest,
			payload: ListDirRequestPayload{
				ReqID:        "req-1",
				Path:         "/data",
				IncludeFiles: true,
			},
		},
		{
			name: "fs.list_dir.result",
			typ:  FrameListDirResponse,
			payload: func() ListDirResponsePayload {
				size := int64(42)
				return ListDirResponsePayload{
					ReqID: "req-1",
					Path:  "/data",
					Entries: []DirEntry{
						{Name: "sub", Path: "/data/sub", IsDir: true, HasChildren: true},
						{Name: "file.txt", Path: "/data/file.txt", IsDir: false, Size: &size},
					},
					Truncated: false,
				}
			}(),
		},
		{
			name: "fs.list_dir.result-error",
			typ:  FrameListDirResponse,
			payload: ListDirResponsePayload{
				ReqID:     "req-2",
				ErrorCode: "permission_denied",
				Error:     "directory is not readable",
			},
		},
	}
}

func TestRoundTripAllFrameTypes(t *testing.T) {
	for _, tc := range validFrames(t) {
		t.Run(tc.name, func(t *testing.T) {
			frame, err := NewFrame(tc.typ, tc.payload)
			if err != nil {
				t.Fatalf("NewFrame() error = %v", err)
			}
			if frame.Version != ProtocolVersion {
				t.Fatalf("Version = %d, want %d", frame.Version, ProtocolVersion)
			}
			if frame.Type != tc.typ {
				t.Fatalf("Type = %q, want %q", frame.Type, tc.typ)
			}
			if frame.Timestamp.IsZero() {
				t.Fatal("Timestamp is zero")
			}
			frame.ID = "frame-1"

			data, err := Encode(frame)
			if err != nil {
				t.Fatalf("Encode() error = %v", err)
			}
			// Assert the wire envelope carries the expected keys.
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(data, &raw); err != nil {
				t.Fatalf("wire JSON invalid: %v", err)
			}
			for _, key := range []string{"v", "type", "id", "ts", "payload"} {
				if _, ok := raw[key]; !ok {
					t.Fatalf("wire envelope missing %q: %s", key, data)
				}
			}
			var version int
			if err := json.Unmarshal(raw["v"], &version); err != nil || version != 1 {
				t.Fatalf("wire v = %s (err %v), want 1", raw["v"], err)
			}
			if _, err := time.Parse(time.RFC3339, strings.Trim(string(raw["ts"]), `"`)); err != nil {
				// time.Time marshals RFC3339Nano; RFC3339 parser accepts it too
				// because fractional seconds are optional. Report failures.
				t.Fatalf("wire ts is not RFC3339: %s (%v)", raw["ts"], err)
			}

			decoded, err := Decode(data)
			if err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
			if decoded.Version != frame.Version || decoded.Type != frame.Type ||
				decoded.ID != frame.ID || !decoded.Timestamp.Equal(frame.Timestamp) {
				t.Fatalf("decoded envelope = %+v, want %+v", decoded, frame)
			}
			if string(decoded.Payload) != string(frame.Payload) {
				t.Fatalf("decoded payload = %s, want %s", decoded.Payload, frame.Payload)
			}

			// Re-encoding the decoded frame must produce identical bytes.
			reencoded, err := Encode(decoded)
			if err != nil {
				t.Fatalf("Encode(decoded) error = %v", err)
			}
			if string(reencoded) != string(data) {
				t.Fatalf("re-encoded frame differs:\n%s\n%s", reencoded, data)
			}
		})
	}
}

func TestDecodePayloadAllTypes(t *testing.T) {
	for _, tc := range validFrames(t) {
		t.Run(tc.name, func(t *testing.T) {
			frame, err := NewFrame(tc.typ, tc.payload)
			if err != nil {
				t.Fatalf("NewFrame() error = %v", err)
			}
			switch tc.typ {
			case FrameHello:
				got, err := DecodePayload[HelloPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if got.Hostname != "backup-host" || len(got.Capabilities) != 1 {
					t.Fatalf("decoded hello = %+v", got)
				}
			case FrameHelloAck:
				got, err := DecodePayload[HelloAckPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if got.AgentID != "agent-1" || got.HeartbeatIntervalSec != 30 {
					t.Fatalf("decoded hello_ack = %+v", got)
				}
			case FramePing:
				got, err := DecodePayload[PingPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if tc.name == "ping-nonce" && got.Nonce != "abc123" {
					t.Fatalf("decoded ping nonce = %q", got.Nonce)
				}
			case FramePong:
				got, err := DecodePayload[PongPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if tc.name == "pong-nonce" && got.Nonce != "abc123" {
					t.Fatalf("decoded pong nonce = %q", got.Nonce)
				}
			case FrameRunDispatch:
				got, err := DecodePayload[RunDispatchPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if got.RunID != "run-1" || got.RepoAuth == nil || got.RepoAuth.Token != "drey_ep_secret" {
					t.Fatalf("decoded dispatch = %+v", got)
				}
				if len(got.Sources) != 2 || len(got.Excludes) != 1 || len(got.Tags) != 1 {
					t.Fatalf("decoded dispatch slices = %+v", got)
				}
			case FrameRunCancel:
				got, err := DecodePayload[RunCancelPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if got.RunID != "run-1" || got.Reason != "user requested" {
					t.Fatalf("decoded cancel = %+v", got)
				}
			case FrameRunEvent:
				got, err := DecodePayload[RunEventPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if got.Progress == nil || got.Progress.FilesDone != 5 || got.Summary == nil || got.Summary.FilesNew != 5 {
					t.Fatalf("decoded event = %+v", got)
				}
				if got.Level != "info" || got.Message != "backing up" || len(got.Warnings) != 1 {
					t.Fatalf("decoded event fields = %+v", got)
				}
				if !got.Timestamp.Equal(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)) {
					t.Fatalf("decoded event timestamp = %v", got.Timestamp)
				}
			case FrameRunResult:
				got, err := DecodePayload[RunResultPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if got.RunID != "run-1" || got.Status != "completed" || got.SnapshotID != "snap-1" {
					t.Fatalf("decoded result = %+v", got)
				}
				if string(got.Summary) != `{"files_new":5}` {
					t.Fatalf("decoded result summary = %s", got.Summary)
				}
				if got.Output != "sanitized restic output" {
					t.Fatalf("decoded result output = %q", got.Output)
				}
			case FrameListDirRequest:
				got, err := DecodePayload[ListDirRequestPayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if got.ReqID != "req-1" || got.Path != "/data" || !got.IncludeFiles {
					t.Fatalf("decoded list_dir request = %+v", got)
				}
			case FrameListDirResponse:
				got, err := DecodePayload[ListDirResponsePayload](frame)
				if err != nil {
					t.Fatalf("DecodePayload() error = %v", err)
				}
				if tc.name == "fs.list_dir.result-error" {
					if got.ReqID != "req-2" || got.ErrorCode != "permission_denied" || got.Error == "" {
						t.Fatalf("decoded list_dir error response = %+v", got)
					}
				} else if got.ReqID != "req-1" || len(got.Entries) != 2 || got.Entries[1].Size == nil || *got.Entries[1].Size != 42 {
					t.Fatalf("decoded list_dir response = %+v", got)
				}
			}
		})
	}
}

func TestDecodeRejectsInvalidEnvelopes(t *testing.T) {
	valid := `{"v":1,"type":"ping","ts":"2026-12-21T12:00:00Z","payload":{}}`
	if _, err := Decode([]byte(valid)); err != nil {
		t.Fatalf("baseline Decode() error = %v", err)
	}

	tests := map[string]string{
		"empty":               ``,
		"whitespace":          "  \n\t ",
		"not JSON":            `not json`,
		"unsupported version": `{"v":2,"type":"ping","ts":"2026-12-21T12:00:00Z","payload":{}}`,
		"missing version":     `{"type":"ping","ts":"2026-12-21T12:00:00Z","payload":{}}`,
		"missing type":        `{"v":1,"ts":"2026-12-21T12:00:00Z","payload":{}}`,
		"empty type":          `{"v":1,"type":"","ts":"2026-12-21T12:00:00Z","payload":{}}`,
		"unknown type":        `{"v":1,"type":"hello.world","ts":"2026-12-21T12:00:00Z","payload":{}}`,
		"missing ts":          `{"v":1,"type":"ping","payload":{}}`,
		"invalid ts":          `{"v":1,"type":"ping","ts":"yesterday","payload":{}}`,
		"missing payload":     `{"v":1,"type":"ping","ts":"2026-12-21T12:00:00Z"}`,
		"null payload":        `{"v":1,"type":"ping","ts":"2026-12-21T12:00:00Z","payload":null}`,
		"array payload":       `{"v":1,"type":"ping","ts":"2026-12-21T12:00:00Z","payload":[]}`,
		"scalar payload":      `{"v":1,"type":"ping","ts":"2026-12-21T12:00:00Z","payload":"x"}`,
		"trailing object":     valid + `{"v":1,"type":"ping","ts":"2026-12-21T12:00:00Z","payload":{}}`,
		"trailing garbage":    valid + `garbage`,
		"unknown field":       `{"v":1,"type":"ping","ts":"2026-12-21T12:00:00Z","payload":{},"extra":true}`,
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			frame, err := Decode([]byte(input))
			if err == nil {
				t.Fatalf("Decode() = %+v, want error", frame)
			}
			if frame != nil {
				t.Fatalf("Decode() returned frame %+v with error", frame)
			}
		})
	}
}

func TestDecodeRejectsMissingRequiredPayloadFields(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		frame   string
	}{
		{name: "hello missing hostname", frame: `"hello"`, payload: `{"os":"linux","arch":"amd64","version":"1","capabilities":["restic.backup"]}`},
		{name: "hello missing os", frame: `"hello"`, payload: `{"hostname":"h","arch":"amd64","version":"1","capabilities":["restic.backup"]}`},
		{name: "hello missing capabilities", frame: `"hello"`, payload: `{"hostname":"h","os":"linux","arch":"amd64","version":"1"}`},
		{name: "hello empty capability", frame: `"hello"`, payload: `{"hostname":"h","os":"linux","arch":"amd64","version":"1","capabilities":[""]}`},
		{name: "hello_ack missing agent_id", frame: `"hello_ack"`, payload: `{"agent_name":"a","heartbeat_interval_sec":30,"server_version":"1"}`},
		{name: "hello_ack zero heartbeat", frame: `"hello_ack"`, payload: `{"agent_id":"a","agent_name":"a","heartbeat_interval_sec":0,"server_version":"1"}`},
		{name: "dispatch missing run_id", frame: `"run.dispatch"`, payload: `{"operation":"backup","repo_url":"/rest/r/","restic_password":"p","sources":["/data"]}`},
		{name: "dispatch missing operation", frame: `"run.dispatch"`, payload: `{"run_id":"r","repo_url":"/rest/r/","restic_password":"p","sources":["/data"]}`},
		{name: "dispatch missing repo_url", frame: `"run.dispatch"`, payload: `{"run_id":"r","operation":"backup","restic_password":"p","sources":["/data"]}`},
		{name: "dispatch missing password", frame: `"run.dispatch"`, payload: `{"run_id":"r","operation":"backup","repo_url":"/rest/r/","sources":["/data"]}`},
		{name: "dispatch missing sources", frame: `"run.dispatch"`, payload: `{"run_id":"r","operation":"backup","repo_url":"/rest/r/","restic_password":"p"}`},
		{name: "dispatch empty source", frame: `"run.dispatch"`, payload: `{"run_id":"r","operation":"backup","repo_url":"/rest/r/","restic_password":"p","sources":[""]}`},
		{name: "dispatch repo_auth missing token", frame: `"run.dispatch"`, payload: `{"run_id":"r","operation":"backup","repo_url":"/rest/r/","repo_auth":{"username":"u","token":""},"restic_password":"p","sources":["/data"]}`},
		{name: "cancel missing run_id", frame: `"run.cancel"`, payload: `{"reason":"x"}`},
		{name: "event missing run_id", frame: `"run.event"`, payload: `{"type":"run.progress"}`},
		{name: "event missing type", frame: `"run.event"`, payload: `{"run_id":"r"}`},
		{name: "result missing run_id", frame: `"run.result"`, payload: `{"status":"completed"}`},
		{name: "result missing status", frame: `"run.result"`, payload: `{"run_id":"r"}`},
		{name: "result invalid summary", frame: `"run.result"`, payload: `{"run_id":"r","status":"completed","summary":`},
		{name: "unknown payload field", frame: `"ping"`, payload: `{"unexpected":true}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"v":1,"type":` + tc.frame + `,"ts":"2026-12-21T12:00:00Z","payload":` + tc.payload + `}`
			frame, err := Decode([]byte(raw))
			if err == nil {
				t.Fatalf("Decode() = %+v, want error", frame)
			}
		})
	}
}

func TestNewFrameAndEncodeValidation(t *testing.T) {
	if _, err := NewFrame(FrameType("unknown"), PingPayload{}); err == nil {
		t.Fatal("NewFrame(unknown) error = nil, want error")
	}
	if _, err := NewFrame(FrameHello, PingPayload{}); err == nil {
		t.Fatal("NewFrame(hello, ping payload) error = nil, want error")
	}
	if _, err := NewFrame(FrameRunDispatch, RunDispatchPayload{RunID: "r"}); err == nil {
		t.Fatal("NewFrame(incomplete dispatch) error = nil, want error")
	}
	if _, err := NewFrame(FramePing, nil); err != nil {
		t.Fatalf("NewFrame(ping, nil) error = %v", err)
	}

	if _, err := Encode(nil); err == nil {
		t.Fatal("Encode(nil) error = nil, want error")
	}
	base, err := NewFrame(FramePing, PingPayload{})
	if err != nil {
		t.Fatalf("NewFrame() error = %v", err)
	}

	cases := map[string]func(*Frame){
		"bad version":       func(f *Frame) { f.Version = 2 },
		"missing type":      func(f *Frame) { f.Type = "" },
		"unknown type":      func(f *Frame) { f.Type = "bogus" },
		"missing timestamp": func(f *Frame) { f.Timestamp = time.Time{} },
		"missing payload":   func(f *Frame) { f.Payload = nil },
		"null payload":      func(f *Frame) { f.Payload = json.RawMessage("null") },
		"array payload":     func(f *Frame) { f.Payload = json.RawMessage("[]") },
		"mismatched type": func(f *Frame) {
			f.Type = FrameHello
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			copied := *base
			mutate(&copied)
			if data, err := Encode(&copied); err == nil {
				t.Fatalf("Encode() = %s, want error", data)
			}
		})
	}
}

func TestRunResultPayloadWithoutOutputIsBackwardCompatible(t *testing.T) {
	raw := `{"v":1,"type":"run.result","ts":"2026-12-21T12:00:00Z","payload":{"run_id":"run-old","status":"completed","exit_code":0}}`
	frame, err := Decode([]byte(raw))
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	got, err := DecodePayload[RunResultPayload](frame)
	if err != nil {
		t.Fatalf("DecodePayload() error = %v", err)
	}
	if got.RunID != "run-old" || got.Status != "completed" || got.Output != "" {
		t.Fatalf("decoded older result = %+v, want empty output", got)
	}
}

func TestNewFrameAndValidateRejectInvalidRunResultSummary(t *testing.T) {
	payload := RunResultPayload{
		RunID:   "run-1",
		Status:  "completed",
		Summary: json.RawMessage("{"),
	}
	if err := payload.Validate(); err == nil {
		t.Fatal("RunResultPayload.Validate() error = nil, want invalid summary error")
	}
	frame, err := NewFrame(FrameRunResult, payload)
	if err == nil {
		t.Fatalf("NewFrame(invalid summary) = %+v, want error", frame)
	}
	if !strings.Contains(err.Error(), "summary") {
		t.Fatalf("NewFrame(invalid summary) error = %v, want summary validation error", err)
	}
}

func TestDecodePayloadRejectsWrongType(t *testing.T) {
	frame, err := NewFrame(FramePing, PingPayload{Nonce: "n"})
	if err != nil {
		t.Fatalf("NewFrame() error = %v", err)
	}
	if got, err := DecodePayload[PongPayload](frame); err == nil {
		t.Fatalf("DecodePayload[PongPayload](ping frame) = %+v, want error", got)
	}
	if _, err := DecodePayload[PingPayload](nil); err == nil {
		t.Fatal("DecodePayload(nil) error = nil, want error")
	}
	// Raw nil payload should be rejected too.
	if _, err := DecodePayload[PingPayload](&Frame{}); err == nil {
		t.Fatal("DecodePayload(zero frame) error = nil, want error")
	}
}

func TestFrameTypeValid(t *testing.T) {
	valid := []FrameType{
		FrameHello, FrameHelloAck, FramePing, FramePong,
		FrameRunDispatch, FrameRunCancel, FrameRunEvent, FrameRunResult,
		FrameListDirRequest, FrameListDirResponse,
	}
	for _, typ := range valid {
		if !typ.Valid() {
			t.Fatalf("FrameType(%q).Valid() = false, want true", typ)
		}
	}
	for _, typ := range []FrameType{"", "run.log", "HELLO", "ping "} {
		if typ.Valid() {
			t.Fatalf("FrameType(%q).Valid() = true, want false", typ)
		}
	}
}

func TestRedactionNeverLeaksCredentials(t *testing.T) {
	auth := &RepoAuth{Username: "agent", Token: "drey_ep_super_secret_token"}
	plain := RunDispatchPayload{
		RunID:          "run-1",
		Operation:      "backup",
		RepoURL:        "/rest/prod/",
		RepoAuth:       auth,
		ResticPassword: "restic_super_secret_password",
		Sources:        []string{"/data"},
	}
	for _, rendered := range []string{
		fmt.Sprintf("%v", auth),
		fmt.Sprintf("%+v", auth),
		fmt.Sprintf("%#v", auth),
		fmt.Sprintf("%s", auth),
		fmt.Sprintf("%v", plain),
		fmt.Sprintf("%+v", plain),
		fmt.Sprintf("%#v", plain),
		fmt.Sprintf("%s", plain),
	} {
		if strings.Contains(rendered, "drey_ep_super_secret_token") {
			t.Fatalf("rendered value leaks repo token: %q", rendered)
		}
		if strings.Contains(rendered, "restic_super_secret_password") {
			t.Fatalf("rendered value leaks restic password: %q", rendered)
		}
		if !strings.Contains(rendered, "***") {
			t.Fatalf("rendered value does not show redaction marker: %q", rendered)
		}
	}

	// Validation errors must not include secret values either.
	bad := plain
	bad.Operation = ""
	_, err := NewFrame(FrameRunDispatch, bad)
	if err == nil {
		t.Fatal("NewFrame(bad dispatch) error = nil, want error")
	}
	for _, needle := range []string{"drey_ep_super_secret_token", "restic_super_secret_password"} {
		if strings.Contains(err.Error(), needle) {
			t.Fatalf("validation error leaks secret: %v", err)
		}
	}

	frame := &Frame{
		Version:   ProtocolVersion,
		Type:      FrameHello,
		Timestamp: time.Now().UTC(),
		Payload:   json.RawMessage(`{`),
	}
	if err := frame.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want malformed payload error")
	}
}

func TestRunDispatchPayloadRedactsExternalRESTAuth(t *testing.T) {
	payload := RunDispatchPayload{
		RunID: "run-1", Operation: "backup", RepoURL: "rest:https://example.com/repo",
		ResticPassword: "repo-password", RestUsername: "basic-user", RestPassword: "basic-password",
		Sources: []string{"/data"},
	}
	if err := payload.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	for _, rendered := range []string{payload.String(), payload.GoString()} {
		if strings.Contains(rendered, "basic-password") || strings.Contains(rendered, "repo-password") {
			t.Fatalf("dispatch rendering leaked credentials: %s", rendered)
		}
	}
	partial := payload
	partial.RestPassword = ""
	if err := partial.Validate(); err == nil {
		t.Fatal("Validate() accepted partial external REST auth")
	}
}

func TestListDirValidationAndNoPathEcho(t *testing.T) {
	badPaths := []struct {
		name string
		path string
	}{
		{name: "empty", path: ""},
		{name: "relative", path: "secret/relative"},
		{name: "traversal", path: "/var/secret/../etc"},
		{name: "control char", path: "/var/secret\x01dir"},
	}
	for _, tc := range badPaths {
		t.Run(tc.name, func(t *testing.T) {
			req := ListDirRequest{ReqID: "req-1", Path: tc.path}
			err := req.Validate()
			if err == nil {
				t.Fatalf("Validate(%q) error = nil, want error", tc.path)
			}
			if tc.path != "" && strings.Contains(err.Error(), tc.path) {
				t.Fatalf("validation error leaked raw path: %v", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("validation error leaked path segment: %v", err)
			}
		})
	}
	if err := (ListDirRequest{ReqID: "", Path: "/data"}).Validate(); err == nil {
		t.Fatal("expected error for missing req_id on ListDirRequest")
	}
	if err := (ListDirRequest{ReqID: "r", Path: `C:\Users\Alice`}).Validate(); err != nil {
		t.Fatalf("expected Windows absolute path to validate: %v", err)
	}
	neg := int64(-1)
	if err := (ListDirResponse{ReqID: "r", Entries: []DirEntry{{Name: "a", Path: "/a", Size: &neg}}}).Validate(); err == nil {
		t.Fatal("expected error for negative file size")
	}
	if err := (ListDirResponse{ReqID: "", Entries: nil}).Validate(); err == nil {
		t.Fatal("expected error for missing req_id on ListDirResponse")
	}
}
