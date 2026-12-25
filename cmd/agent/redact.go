package main

import (
	"encoding/base64"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/redact"
)

// redactSecrets removes credentials from text before it is logged or sent
// over the control plane via the unified internal/redact package. It covers URL
// userinfo, all Drey token prefixes, Authorization headers, and exact supplied
// secrets (including URL-escaped and Basic-auth forms).
func redactSecrets(text string, secrets ...string) string {
	if text == "" {
		return text
	}
	return redact.Secrets(text, redact.ExpandedSecrets(secrets...)...)
}

// dispatchSecrets builds the redaction list for a dispatched run. It includes
// the agent token, the restic repository password and the run-scoped REST
// credential (raw, URL-escaped and HTTP Basic base64 forms).
func dispatchSecrets(agentToken string, dispatch agentproto.RunDispatchPayload) []string {
	secrets := []string{agentToken, dispatch.ResticPassword}
	if dispatch.RepoAuth != nil {
		user := dispatch.RepoAuth.Username
		token := dispatch.RepoAuth.Token
		secrets = append(secrets, token, user+":"+token)
		secrets = append(secrets, base64.StdEncoding.EncodeToString([]byte(user+":"+token)))
	}
	if dispatch.RestPassword != "" || dispatch.RestUsername != "" {
		user := dispatch.RestUsername
		password := dispatch.RestPassword
		secrets = append(secrets, password, user+":"+password)
		secrets = append(secrets, base64.StdEncoding.EncodeToString([]byte(user+":"+password)))
	}
	return secrets
}
