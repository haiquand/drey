package main

import (
	"encoding/base64"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/haiquand/drey/internal/agentproto"
)

var urlUserInfoPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^\s/@'"` + "`" + `]+@`)

var tokenPrefixes = []string{
	"drey_ag_",
	"drey_ep_",
	"drey_rp_",
	"drey_join_",
}

// redactSecrets removes credentials from text before it is logged or sent
// over the control plane. It collapses URL userinfo, known Drey token prefixes
// and every supplied exact secret (including URL-escaped and Basic-auth forms).
func redactSecrets(text string, secrets ...string) string {
	if text == "" {
		return text
	}
	out := urlUserInfoPattern.ReplaceAllString(text, "${1}***@")
	for _, prefix := range tokenPrefixes {
		out = redactTokenPrefix(out, prefix)
	}

	expanded := make([]string, 0, len(secrets)*4)
	seen := make(map[string]struct{}, len(secrets)*4)
	add := func(secret string) {
		if secret == "" {
			return
		}
		if _, ok := seen[secret]; ok {
			return
		}
		seen[secret] = struct{}{}
		expanded = append(expanded, secret)
	}
	for _, secret := range secrets {
		add(secret)
		add(url.PathEscape(secret))
		add(url.QueryEscape(secret))
		userInfo := url.UserPassword("u", secret).String()
		if encoded, ok := strings.CutPrefix(userInfo, "u:"); ok {
			add(encoded)
		}
	}
	sort.SliceStable(expanded, func(i, j int) bool {
		return len(expanded[i]) > len(expanded[j])
	})
	for _, secret := range expanded {
		out = strings.ReplaceAll(out, secret, "***")
	}
	return out
}

func redactTokenPrefix(text, prefix string) string {
	for {
		idx := strings.Index(text, prefix)
		if idx < 0 {
			return text
		}
		end := idx + len(prefix)
		for end < len(text) && isTokenChar(text[end]) {
			end++
		}
		text = text[:idx] + "***" + text[end:]
	}
}

func isTokenChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case strings.ContainsRune("-_.~+/=%", rune(c)):
		return true
	default:
		return false
	}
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
