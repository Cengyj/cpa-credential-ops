package quality

import (
	"context"
	"errors"
	"slices"
)

// Group guards apply only to current group-level mechanisms. Current independent
// routes do not inherit an obsolete group's ordinary suspension or recovery right.
func groupGuard(records map[string]*CredentialDisposition, t Target) *CredentialDisposition {
	if t.ProviderGroupID == "" || t.ProviderDisableUnit == "route" {
		return nil
	}
	var confirmed *CredentialDisposition
	for _, d := range records {
		if activeDisposition(d) && d.Snapshot.ProviderMechanism == "group_disabled" && d.Snapshot.ProviderGroupID == t.ProviderGroupID {
			if d.State != "disabled" {
				return d
			}
			confirmed = d
		}
	}
	return confirmed
}

// A group enablement is observed as one local transition. Check the complete
// current group independently of the old recovery plan. Old members are retired
// locally, including keys replaced since the historical group action.
func (en *Engine) observeEnabledProviderGroupLocked(ctx context.Context, targets []Target, old *CredentialDisposition, read snapshotReader) error {
	if read == nil || !en.Capabilities().ManagementSession {
		return errors.New("management_session_required: background management connection is not ready")
	}
	byID := make(map[string]Target, len(targets))
	for _, t := range targets {
		if _, duplicate := byID[t.AuthID]; duplicate {
			return errors.New("blocked: provider catalog contains duplicate identities")
		}
		byID[t.AuthID] = t
	}
	anchor, present := byID[old.AuthID]
	if !present {
		for _, t := range targets {
			if t.ProviderGroupID == old.Snapshot.ProviderGroupID {
				anchor, present = t, true
				break
			}
		}
	}
	if !present || !anchor.identityVerified || anchor.identityConflict || !ruleSubjectEnabled(anchor) || anchor.ProviderDisableUnit == "route" {
		return errors.New("blocked: current provider group identity cannot be verified")
	}
	current, err := read(ctx, anchor.AuthID, anchor.AuthIndex)
	if err != nil {
		return err
	}
	if current.Disabled || len(current.ProviderMembers) == 0 || current.ProviderMechanism != "group_disabled" ||
		current.ProviderGroupID != old.Snapshot.ProviderGroupID || current.Fingerprint == "" || !contains(current.ProviderMembers, anchor.AuthID) {
		return errors.New("blocked: current provider group identity or enablement cannot be verified")
	}
	for _, t := range targets {
		if t.ProviderGroupID == current.ProviderGroupID && t.ProviderDisableUnit != "route" && !contains(current.ProviderMembers, t.AuthID) {
			return errors.New("blocked: provider directory and group members disagree")
		}
	}
	for id, d := range en.managed {
		if activeDisposition(d) && d.Snapshot.ProviderGroupID == current.ProviderGroupID &&
			(!en.currentDirectoryAuthority(ctx, id) || !ordinaryDisposition(d) || en.credentialWriteInFlightLocked(d)) {
			return errors.New("blocked: provider group handling changed or remains in flight")
		}
	}
	for _, id := range current.ProviderMembers {
		t, present := byID[id]
		if !present || !t.identityVerified || t.identityConflict || !ruleSubjectEnabled(t) ||
			t.QualityPaused || t.RetainedPause || en.localPause(RunConfig{AuthID: id}) != "" || t.ProviderGroupID != current.ProviderGroupID {
			return errors.New("blocked: current provider group enablement cannot be verified for every current member")
		}
		s, err := read(ctx, id, t.AuthIndex)
		if err != nil {
			return err
		}
		if s.Disabled || s.AuthID != t.AuthID || s.AuthIndex != t.AuthIndex || s.Provider != t.Provider ||
			!sameProviderGroupPlan(s, current) {
			return errors.New("blocked: provider group identity, membership or enablement changed during the read")
		}
		if hold := en.loginWaitLocked(RunConfig{AuthID: id}); hold != nil {
			return errors.New("blocked: provider group member login is not reconciled")
		}
	}
	update := changes()
	for id, d := range en.managed {
		if !activeDisposition(d) || d.Snapshot.ProviderGroupID != current.ProviderGroupID || d.Snapshot.ProviderMechanism != "group_disabled" {
			continue
		}
		next := *d
		next.State, next.UpdatedAt = "externally_enabled", en.now()
		update.dispositions = append(update.dispositions, &next)
		en.expireCredentialEvidenceLocked(update, id)
	}
	update.audits = append(update.audits, en.audit("credential_external_enable", old.RuleID, old.RunID, old.ActionID,
		"CPA enablement confirmed for the complete current provider group; matching ordinary sources retired without a CPA write"))
	return en.commitLocked(update)
}

func providerWriteAllowed(r *Rule, s CredentialSnapshot) bool {
	if r == nil || r.LegacyProviderObservation || !contains(r.ObjectTypes, "provider") {
		return false
	}
	return s.Provider == "codex" && s.ProviderMechanism == "excluded_models" &&
		len(s.ProviderMembers) == 1 && s.ProviderMembers[0] == s.AuthID
}

func sameProviderGroupPlan(a, b CredentialSnapshot) bool {
	return a.ProviderGroupID != "" && a.ProviderGroupID == b.ProviderGroupID && a.ProviderMechanism == b.ProviderMechanism &&
		a.Fingerprint != "" && a.Fingerprint == b.Fingerprint && a.Disabled == b.Disabled &&
		slices.Equal(a.ProviderMembers, b.ProviderMembers)
}

// Recheck the selected route and its current rule binding before journaling a write.
func (en *Engine) providerWriteSnapshotMatches(ctx context.Context, h managedHost, expected CredentialSnapshot, run *Run, r *Rule, errorUpgrade bool) bool {
	targets, err := decisionReadLocked(en, ctx, run, r, func() ([]Target, error) { return en.host.Targets(ctx) })
	if err != nil {
		return false
	}
	var current *Target
	for _, t := range targets {
		if t.AuthID != expected.AuthID {
			continue
		}
		if current != nil || providerBindingProblem(t) != nil || t.ProviderGroupID != expected.ProviderGroupID ||
			t.QualityPaused || t.RetainedPause || en.localPause(RunConfig{AuthID: t.AuthID}) != "" || r.subjectBindingProblem(t) != nil {
			return false
		}
		current = &t
	}
	if current == nil {
		return false
	}
	snapshot, err := decisionReadLocked(en, ctx, run, r, func() (CredentialSnapshot, error) {
		return h.CredentialSnapshot(ctx, current.AuthID, current.AuthIndex)
	})
	if err != nil || snapshot.Disabled != current.ManualDisabled || !sameRetainedSnapshot(snapshot, expected) {
		return false
	}
	if d := en.managed[snapshot.AuthID]; activeDisposition(d) {
		return d.State == "disabled" && errorPolicyDisabled(d).Code == "" && sameCredentialEntry(snapshot, d.Snapshot) && (errorUpgrade || answerOwner(d) == r.ID)
	}
	return !groupTargetBlocked(en.managed, *current)
}

func (en *Engine) decideProviderLocked(run *Run, r *Rule, c *changeSet, verdict, operation, condition string) {
	out := c.runs[run.ID]
	snapshot := *run.Config.ManagedProbe
	finish := func(status string) {
		out.ActionStatus = status
		_ = en.commitManagedDecisionLocked(c, r.ID, run.ID)
	}
	if !providerWriteAllowed(r, snapshot) || condition != "" && operation != disableCredential {
		finish("observe_only")
		return
	}
	prior := en.managed[snapshot.AuthID]
	restore := snapshot.Disabled && condition == "" && verdict == "correct" && canRecoverDisabled(r, prior)
	errorOnDisabled := snapshot.Disabled && condition != "" && operation == disableCredential
	if !restore && !errorOnDisabled && (snapshot.Disabled || !credentialMutation(operation) || condition == "" && verdict != "incorrect") {
		status := "observe_only"
		if snapshot.Disabled {
			status = "credential_kept_disabled"
		} else if verdict == "unknown" {
			status = "insufficient_evidence"
		}
		finish(status)
		return
	}
	h, ok := en.host.(managedHost)
	if !ok || !en.Capabilities().ManagementSession {
		finish("management_session_required")
		return
	}
	if !en.providerWriteSnapshotMatches(en.ctx, h, snapshot, run, r, errorOnDisabled) {
		if !en.decisionCurrentLocked(run, r) {
			return
		}
		finish("credential_changed")
		return
	}
	if run.Config.CatalogMissingModel != "" && !en.confirmCatalogActionLocked(run, r) {
		if !en.decisionCurrentLocked(run, r) {
			return
		}
		finish("catalog_action_unconfirmed")
		return
	}
	now := en.now()
	intent := CredentialDisposition{AuthID: snapshot.AuthID, RuleID: r.ID, RuleRevision: r.Revision, ActionID: ID(),
		RunID: run.ID, TriggerAuthID: run.Config.AuthID, TriggerRunID: run.ID, Operation: operation, Snapshot: snapshot, Models: slices.Clone(r.Models),
		UpstreamCondition: condition, CatalogMissingModel: run.Config.CatalogMissingModel, CreatedAt: now, UpdatedAt: now}
	if condition != "" {
		en.setErrorSource(&intent, run, condition)
	}
	if errorOnDisabled {
		intent.State = "disabled"
		if activeDisposition(prior) {
			intent = *prior
			intent.AnswerOwnerRuleID = answerOwner(prior)
			en.setErrorSource(&intent, run, condition)
		}
		c.disposition = &intent
		en.cancelManagedRuns(c, snapshot.AuthID, run.ID)
		c.audits = append(c.audits, en.audit("error_policy_disabled", r.ID, run.ID, intent.ActionID, "Confirmed upstream condition on a disabled route; original answer ownership retained without a CPA write"))
		finish("credential_kept_disabled")
		return
	}

	switch {
	case restore:
		intent.State, intent.Operation = "restore_pending", "restore_credential"
		if activeDisposition(prior) && sameCredentialEntry(snapshot, prior.Snapshot) {
			intent.AnswerOwnerRuleID = answerOwner(prior)
			intent.Snapshot.ProviderExclusionSource = prior.Snapshot.ProviderExclusionSource
		}
	case operation == deleteCredential:
		intent.State = "delete_pending"
	default:
		intent.State = "disable_pending"
		if condition == "" {
			intent.AnswerOwnerRuleID = r.ID
		}
	}
	c.disposition = &intent
	if !restore {
		en.cancelManagedRuns(c, snapshot.AuthID, run.ID)
	}
	out.ActionStatus, out.CredentialAction = intent.State, intent.Operation
	c.audits = append(c.audits, en.audit(intent.State, r.ID, run.ID, intent.ActionID, "Verified the selected Codex route before a conditional configuration write"))
	if err := en.commitManagedDecisionLocked(c, r.ID, run.ID); err != nil {
		return
	}

	next, err := en.applyCredentialIntentLocked(h, intent)
	if err == nil && operation != deleteCredential && (!sameCredentialEntry(next.Snapshot, snapshot) || !sameCredential(next.Snapshot, snapshot) ||
		next.Snapshot.Disabled == restore || !slices.Equal(next.Snapshot.ProviderMembers, snapshot.ProviderMembers)) {
		err = errors.New("CPA provider state was not confirmed for the selected route")
	}
	update := changes()
	out = cloneRun(en.runs[run.ID])
	update.runs[out.ID] = out
	out.ActionStatus = "credential_suspended"
	switch next.State {
	case "restored":
		out.ActionStatus = "credential_restored"
	case "deleted":
		out.ActionStatus = "credential_removed"
	}
	detail := "Verified the resulting CPA configuration and runtime route"
	if err != nil {
		next.State, next.Snapshot, out.ActionStatus = "attention", snapshot, "credential_action_uncertain"
		detail = scrubError(err)
		if errors.Is(err, errProviderPrecondition) {
			next.State, out.ActionStatus = "precondition_failed", "provider_config_conflict"
			if prior != nil {
				next = *prior
			}
		}
	}
	next.UpdatedAt = en.now()
	update.disposition = &next
	update.audits = append(update.audits, en.audit(out.ActionStatus, r.ID, run.ID, intent.ActionID, detail))
	_ = en.commitLocked(update)
}

func (en *Engine) canAcknowledgeHandlingLocked(d *CredentialDisposition, rule *Rule) bool {
	// Commands always read live state on both sides of the authority check.
	return en.checkHandlingGroupLocked(d, rule, func(id string) bool {
		return en.localPause(RunConfig{AuthID: id}) != ""
	})
}

func (en *Engine) checkHandlingGroupLocked(d *CredentialDisposition, rule *Rule, paused func(string) bool) bool {
	if !en.canAcknowledgeMemberLocked(d, rule, paused) {
		return false
	}
	if d.Snapshot.ProviderMechanism != "group_disabled" {
		return true
	}
	members := d.Snapshot.ProviderMembers
	if d.Snapshot.ProviderGroupID == "" || !contains(members, d.AuthID) {
		return false
	}
	seen := make(map[string]bool, len(members))
	for _, id := range members {
		member := en.managed[id]
		if seen[id] || !en.canAcknowledgeMemberLocked(member, rule, paused) || member.ActionID != d.ActionID || member.RuleID != d.RuleID ||
			member.Snapshot.ProviderGroupID != d.Snapshot.ProviderGroupID || member.Snapshot.ProviderMechanism != "group_disabled" ||
			!slices.Equal(member.Snapshot.ProviderMembers, members) {
			return false
		}
		seen[id] = true
	}
	return true
}

func (en *Engine) acknowledgeProviderGroupLocked(ctx context.Context, rule *Rule, disposition *CredentialDisposition, targets []Target) error {
	members := disposition.Snapshot.ProviderMembers
	seen := make(map[string]bool)
	var current *CredentialSnapshot
	for _, t := range targets {
		if t.ProviderGroupID != disposition.Snapshot.ProviderGroupID {
			continue
		}
		s, err := en.acknowledgedTargetSnapshot(ctx, t)
		if err != nil {
			return err
		}
		if seen[t.AuthID] || s.ProviderMechanism != "group_disabled" || s.ProviderGroupID != t.ProviderGroupID || len(s.ProviderMembers) == 0 || !contains(s.ProviderMembers, s.AuthID) || current != nil && !sameProviderGroupPlan(s, *current) {
			return errors.New("blocked: current provider group identity or membership cannot be verified")
		}
		current = &s
		seen[t.AuthID] = true
	}
	if current != nil && len(seen) != len(current.ProviderMembers) {
		return errors.New("blocked: first verify every current provider group member in CPA")
	}
	for id := range seen {
		config := RunConfig{AuthID: id}
		if !en.currentDirectoryAuthority(ctx, id) || en.localPause(config) != "" || en.loginWaitLocked(config) != nil {
			return errors.New("conflict: current provider group changed during verification")
		}
	}
	if !en.canAcknowledgeHandlingLocked(disposition, rule) {
		return errors.New("conflict: provider group ownership changed")
	}
	update := changes()
	for _, id := range members {
		d := en.managed[id]
		if !en.currentDirectoryAuthority(ctx, id) {
			return errors.New("conflict: provider group ownership changed")
		}
		next := *d
		next.State, next.UpdatedAt = "acknowledged", en.now()
		update.dispositions = append(update.dispositions, &next)
		en.expireCredentialEvidenceLocked(update, id)
	}
	update.audits = append(update.audits, en.audit("credential_handling_acknowledged", disposition.RuleID, "", disposition.ActionID, "Operator released local handling for the complete provider group; rule settings preserved"))
	return en.commitLocked(update)
}
