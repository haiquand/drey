package agenthub

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/store"
)

func TestRunBackupDispatchesExternalRESTBasicAuthAndRedactsIt(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	const (
		restUser     = "rest-basic-user"
		restPassword = "rest-basic-password-2026"
	)
	restRepo, err := env.store.CreateRepository(t.Context(), store.CreateRepositoryParams{
		Name: "external-rest-auth", Type: store.RepoTypeREST,
		Location:     "rest:https://backup.example.net/private",
		Origin:       store.RepoOriginAttach,
		Password:     []byte("external-repo-pw"),
		RestUsername: restUser,
		RestPassword: []byte(restPassword),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.UpsertGrant(t.Context(), store.UpsertGrantParams{
		AgentID: env.agent.ID, RepoID: restRepo.ID, Permission: store.GrantPermissionAppendOnly,
	}); err != nil {
		t.Fatal(err)
	}
	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: restRepo.ID,
			Operation: "backup", Sources: []string{"/data"},
		})
		done <- out
	}()
	frame := env.read(conn, 3*time.Second)
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](frame)
	if err != nil {
		t.Fatal(err)
	}
	if dispatch.RestUsername != restUser || dispatch.RestPassword != restPassword {
		t.Fatalf("dispatch external REST auth = username:%q password_len:%d, want configured credentials",
			dispatch.RestUsername, len(dispatch.RestPassword))
	}
	if strings.Contains(dispatch.String(), restPassword) || strings.Contains(dispatch.GoString(), restPassword) {
		t.Fatal("dispatch redaction leaked external REST password")
	}
	basic := base64.StdEncoding.EncodeToString([]byte(restUser + ":" + restPassword))
	// Agent echoes credentials in its error output; Hub persistence must redact.
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "failed", ExitCode: 1,
		Error:  "auth failed password=" + restPassword + " basic=" + basic,
		Output: "output password=" + restPassword + " basic=" + basic,
	})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("rest auth run did not finish")
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	logContent := ""
	if log, logErr := env.store.GetRunLog(t.Context(), run.ID); logErr == nil {
		logContent = log.Content
	}
	for name, text := range map[string]string{"error": stored.ErrorMsg, "log": logContent} {
		if strings.Contains(text, restPassword) || strings.Contains(text, basic) || strings.Contains(text, restUser+":"+restPassword) {
			t.Fatalf("stored %s leaked external REST credentials: %q", name, text)
		}
	}
}
