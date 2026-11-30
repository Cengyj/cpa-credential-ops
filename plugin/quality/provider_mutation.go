package quality

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func singleCodexRoute(s CredentialSnapshot) bool {
	return s.ProviderMechanism == "excluded_models" && providerFamily(s.AuthID, s.Provider) == "codex" &&
		s.AuthIndex != "" && s.Name != "" && s.Fingerprint != "" && s.ProviderGroupID != "" &&
		len(s.ProviderMembers) == 1 && s.ProviderMembers[0] == s.AuthID
}

// ETags cover the whole CPA configuration. Re-read and compare the selected
// unit immediately before the PUT. A concurrent write after that read yields
// 412. An unrelated earlier write does not invalidate an owned route forever.
func (h *NativeHost) setProviderDisabled(ctx context.Context, expected CredentialSnapshot, disabled bool) (CredentialSnapshot, error) {
	if h.Management == nil || !singleCodexRoute(expected) {
		return CredentialSnapshot{}, errProviderPrecondition
	}
	h.Management.providerEdit.Lock()
	defer h.Management.providerEdit.Unlock()
	r, err := h.pinnedConfiguredRoute(ctx, expected.AuthID, expected.AuthIndex)
	if err != nil {
		return CredentialSnapshot{}, fmt.Errorf("%w: %v", errProviderPrecondition, err)
	}
	before := r.snapshot()
	if expected.Disabled == disabled || !sameRetainedSnapshot(expected, before) {
		return CredentialSnapshot{}, errProviderPrecondition
	}
	next := withoutWildcard(configStrings(r.effective("excluded-models")))
	if disabled {
		next = append(next, "*")
	}
	if !disabled && (expected.ProviderExclusionSource == "inherited" || expected.ProviderExclusionSource == "null") && slices.Equal(next, configStrings(r.group["excluded-models"])) {
		if expected.ProviderExclusionSource == "null" {
			r.key["excluded-models"] = nil
		} else {
			delete(r.key, "excluded-models")
		}
	} else {
		r.key["excluded-models"] = next
	}
	_, err = h.Management.putCodexConfiguration(ctx, r.familyList, r.etag)
	if err != nil {
		return CredentialSnapshot{}, err
	}
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, readErr := h.pinnedConfiguredRoute(deadline, expected.AuthID, expected.AuthIndex)
		if readErr == nil && current.groupID == r.groupID && current.disabled == disabled {
			after := current.snapshot()
			if sameCredential(expected, after) {
				if disabled {
					after.ProviderExclusionSource = before.ProviderExclusionSource
				}
				return after, nil
			}
		}
		select {
		case <-deadline.Done():
			return CredentialSnapshot{}, errors.New("management_uncertain: CPA could not confirm the selected Codex route status")
		case <-ticker.C:
		}
	}
}

// All callers own a private, validated copy of the family returned by CPA.
// Send only persisted fields, retaining unknown fields and exact JSON numbers.
func stripCodexConfigIndices(groups []providerObject) {
	for _, group := range groups {
		stripProviderIndex(group)
		for _, key := range configList(group["keys"]) {
			stripProviderIndex(key)
		}
	}
}

func (m *ManagementClient) putCodexConfiguration(ctx context.Context, groups []providerObject, beforeTag string) (string, error) {
	if ctx.Err() != nil || groups == nil || !strongConfigTag.MatchString(beforeTag) {
		return "", errProviderPrecondition
	}
	stripCodexConfigIndices(groups)
	resp, err := m.conditionalResponse(ctx, http.MethodPut, providerConfigPath+"/codex", groups, beforeTag)
	if err != nil {
		return "", errors.New("management_uncertain: CPA did not confirm the conditional configuration update")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return "", errProviderPrecondition
	}
	tag := resp.Header.Get("ETag")
	if resp.StatusCode != http.StatusOK || !strongConfigTag.MatchString(tag) || tag == beforeTag {
		return "", fmt.Errorf("management_uncertain: CPA did not confirm the conditional configuration update (HTTP %d)", resp.StatusCode)
	}
	var confirmation struct {
		Status string `json:"status"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(raw) > 4096 || decodeProviderValue(raw, &confirmation) != nil || confirmation.Status != "ok" {
		return "", errors.New("management_uncertain: CPA returned an incomplete confirmation for the configuration update")
	}
	return tag, nil
}

func (h *NativeHost) deleteProviderRoute(ctx context.Context, expected CredentialSnapshot) error {
	if h.Management == nil || !singleCodexRoute(expected) {
		return errProviderPrecondition
	}
	// A conditional PUT replaces the family. Serialize local writers through
	// readback so a sibling route can start from its predecessor's result.
	h.Management.providerEdit.Lock()
	defer h.Management.providerEdit.Unlock()
	r, err := h.pinnedConfiguredRoute(ctx, expected.AuthID, expected.AuthIndex)
	if err != nil || !sameRetainedSnapshot(expected, r.snapshot()) {
		return errProviderPrecondition
	}
	groups := r.familyList
	if len(r.keys) == 1 {
		groups = slices.Delete(groups, r.groupPosition, r.groupPosition+1)
	} else {
		keys := r.group["keys"].([]any)
		r.group["keys"] = slices.Delete(keys, r.keyPosition, r.keyPosition+1)
	}
	tag, err := h.Management.putCodexConfiguration(ctx, groups, r.etag)
	if err != nil {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		absent, err := h.verifyCodexRemoval(deadline, expected, groups, tag)
		if err != nil {
			return errors.New("management_uncertain: the resulting Codex configuration or runtime could not be verified")
		}
		if absent {
			return nil
		}
		select {
		case <-deadline.Done():
			return errors.New("management_uncertain: CPA did not confirm removal of the selected Codex route")
		case <-ticker.C:
		}
	}
}

// Explicit reconciliation only observes the original route. An unreadable
// catalog, a conflicting index or an incomplete configuration cannot prove removal.
func (h *NativeHost) providerRouteAbsent(ctx context.Context, expected CredentialSnapshot) (bool, error) {
	if h.Management == nil || !singleCodexRoute(expected) {
		return false, errProviderPrecondition
	}
	return h.verifyCodexRemoval(ctx, expected, nil, "")
}

func (h *NativeHost) verifyCodexRemoval(ctx context.Context, expected CredentialSnapshot, submitted []providerObject, writtenTag string) (bool, error) {
	dir, err := h.credentialDirectory(ctx)
	if err != nil || dir.ids[""] || dir.indices[""] {
		return false, errors.New("unavailable: CPA credential inventory is incomplete")
	}
	if dir.ids[expected.AuthID] || dir.indices[expected.AuthIndex] {
		return false, nil
	}
	var catalog pluginapi.HostAuthModelsResponse
	if err := h.call(ctx, "host.auth.models", pluginapi.HostAuthModelsRequest{}, &catalog); err != nil || catalog.Credentials == nil {
		return false, errors.New("unavailable: CPA model inventory is incomplete")
	}
	for _, entry := range catalog.Credentials {
		if entry.ID == "" || entry.AuthIndex == "" {
			return false, errors.New("unavailable: CPA model inventory has an incomplete identity")
		}
		if entry.ID == expected.AuthID || entry.AuthIndex == expected.AuthIndex {
			return false, nil
		}
	}
	// Read configuration last: a watcher that has already dropped a runtime
	// entry does not prove that an operator has not re-added its configuration.
	var groups []providerObject
	tag, present, err := h.Management.readProviderValue(ctx, providerConfigPath+"/codex", &groups)
	if err != nil {
		return false, err
	}
	if !present && len(submitted) == 0 {
		// CPA may omit an empty family. Only its canonical path-specific 404
		// is accepted by readProviderValue, after both SDK inventories agree.
		return true, nil
	}
	if !present || !strongConfigTag.MatchString(tag) || writtenTag != "" && tag != writtenTag {
		return false, errors.New("unavailable: CPA Codex configuration revision could not be verified")
	}
	routes, err := configuredCodexRoutes(groups, tag)
	if err != nil {
		return false, err
	}
	for _, r := range routes {
		if r.id == expected.AuthID || r.index == expected.AuthIndex {
			return false, nil
		}
	}
	if writtenTag != "" {
		stripCodexConfigIndices(groups)
		if !reflect.DeepEqual(submitted, groups) {
			return false, errors.New("unavailable: CPA Codex configuration differs from the submitted update")
		}
	}
	return true, nil
}
