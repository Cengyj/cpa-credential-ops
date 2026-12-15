package login

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const (
	accountHeader  = "X-Credential-Ops-Accounts"
	accountVersion = "accounts-v1"
)

// The validator is scoped to this journal and the complete, ordered public
// response. It never stands in for a host read, a permission or a write check.
func (s *Service) accountResponse(headers http.Header) pluginapi.ManagementResponse {
	request := headers.Get(accountHeader)
	basis, conditional := strings.CutPrefix(request, accountVersion+"=")
	if len(headers.Values(accountHeader)) > 1 || conditional && !validAccountBasis(basis) {
		return errorReply(errors.New("invalid_request"))
	}
	items, err := s.Accounts()
	if err != nil {
		return errorReply(err)
	}
	full := reply(http.StatusOK, map[string]any{"items": items})
	if full.StatusCode != http.StatusOK || !conditional && request != accountVersion {
		return full
	}
	// Hash the encoded bytes directly. No second copy of account data is
	// kept in memory, written to the journal or exposed as a plain digest.
	sum := sha256.Sum256(full.Body)
	tag := s.journal.fingerprint("display-accounts-v1", hex.EncodeToString(sum[:]))
	if conditional && hmac.Equal([]byte(tag), []byte(basis)) {
		full = reply(http.StatusOK, map[string]any{"same_as": tag, "total": len(items)})
	}
	full.Headers.Set(accountHeader, accountVersion+"="+tag)
	return full
}

func validAccountBasis(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
