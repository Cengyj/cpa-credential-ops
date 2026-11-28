package login

import (
	"errors"
	"strings"

	auth "github.com/cliproxyapi-plugins/model-quality/login/account"
)

// Candidate is a display query, not commit permission. Slow SDK reads must not
// hold the execution lock, and their results belong only to the captured job
// revision. Commit still performs its own current policy and identity checks.
func (s *Service) Candidate(id string) (Candidate, error) {
	s.mu.Lock()
	if s.closed || s.fault {
		s.mu.Unlock()
		return Candidate{}, errors.New("storage_unavailable")
	}
	jobID := strings.TrimSuffix(id, ":candidate")
	j := s.jobs[jobID]
	if j == nil || j.record.View.CandidateID != id || j.candidate == nil || j.record.View.Status != "awaiting_commit" {
		s.mu.Unlock()
		return Candidate{}, errors.New("not_found")
	}
	view, expected := j.record.View, j.expected
	candidate := j.candidate.Clone()
	plans := append([]string{}, j.knownPlans...)
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	p, err := auth.LoginPrincipalFromAuth(candidate)
	if err != nil {
		return Candidate{}, err
	}
	restrictions := []string{"not_inference_verified", "credential_write_isolation"}
	if expected.AuthID == "" {
		restrictions = append(restrictions, "new_credential_disabled")
	} else {
		target, readErr := s.opts.Manager.QualityTarget(expected.AuthID)
		err = readErr
		restrictions = append(restrictions, target.UnavailableReasons...)
	}
	if err == nil {
		if policyErr := s.checkUploadPlans(candidate, expected, plans); policyErr != nil && policyErr.Error() == "cpa_plan_excluded" {
			restrictions = append(restrictions, "cpa_plan_excluded")
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.fault {
		return Candidate{}, errors.New("storage_unavailable")
	}
	current := s.jobs[jobID]
	if current != j || current.record.View.Revision != view.Revision || current.record.View.CandidateID != id ||
		current.record.View.Status != "awaiting_commit" || current.candidate == nil {
		return Candidate{}, errors.New("conflict")
	}
	if err != nil {
		return Candidate{}, err
	}
	return Candidate{PlanType: auth.LoginPlanType(candidate), ID: id, JobID: jobID, Revision: view.Revision,
		Email: p.Email, AccountID: p.AccountID, UserID: p.UserID, MaskedEmail: Mask(p.Email), AccountIDMasked: Mask(p.AccountID),
		TargetAuthID: candidate.ID, Restrictions: restrictions, Intent: view.Intent}, nil
}
