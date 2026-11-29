//go:build ignore

// Read-only, aggregate inspection of two coordinated, cold plugin database copies.
// No SDK, network, external process, private config, or account secret access is needed.
package main

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"github.com/MoeForge/moego/json"
	"os"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"gopkg.in/yaml.v3"
)

var invalid = errors.New("invalid snapshot structure")

type qualityCounts struct {
	Rules                    int        `json:"rules"`
	SavedGlobalScheduling    *bool      `json:"saved_global_scheduling_enabled"`
	ExplicitTimerPermissions int        `json:"explicit_timer_permissions"`
	SchedulableRules         int        `json:"enabled_scheduled_rules_without_hold"`
	AuthorizedTimers         int        `json:"timers_with_persisted_permission"`
	TimersWithoutNextRun     int        `json:"timers_without_next_run"`
	NextScheduledRun         *time.Time `json:"next_scheduled_run_at"`
	PendingOccurrences       int        `json:"pending_schedule_occurrences"`
	ActiveRuns               int        `json:"queued_or_running_model_runs"`
	ActiveCommands           int        `json:"accepted_or_running_rule_commands"`
	PendingDispositions      int        `json:"pending_credential_writes"`
	ReconciliationHolds      int        `json:"preparing_or_verifying_login_holds"`
}

type accountCounts struct {
	Accounts                int  `json:"accounts"`
	AccountReloginPermits   int  `json:"account_relogin_permissions"`
	InspectionEnabled       bool `json:"inspection_enabled"`
	GlobalReloginEnabled    bool `json:"global_relogin_enabled"`
	Jobs                    int  `json:"jobs"`
	NonterminalJobs         int  `json:"nonterminal_jobs"`
	UnconfirmedTerminalJobs int  `json:"jobs_with_unconfirmed_result"`
	ActiveBatches           int  `json:"accepted_running_or_cancelling_batches"`
	HeldConversions         int  `json:"unconfirmed_conversion_receipts"`
	PendingCommands         int  `json:"pending_account_commands"`
}

type summary struct {
	Quality qualityCounts `json:"quality"`
	Account accountCounts `json:"account"`
	Quiet   bool          `json:"no_pending_work_or_schedulable_rule_in_snapshot"`
}

func snapshot(path string, inspect func(*bolt.Tx) error) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() == 0 {
		return invalid
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{ReadOnly: true, Timeout: 200 * time.Millisecond})
	if err != nil {
		return invalid
	}
	readErr := db.View(func(tx *bolt.Tx) error {
		corrupt := false
		for range tx.Check() {
			corrupt = true
		}
		if corrupt {
			return invalid
		}
		return inspect(tx)
	})
	return errors.Join(readErr, db.Close())
}

func jsonState(raw []byte) (string, error) {
	var v struct {
		State string `json:"state"`
	}
	if json.Unmarshal(raw, &v) != nil || v.State == "" {
		return "", invalid
	}
	return v.State, nil
}

func inspectQuality(tx *bolt.Tx, q *qualityCounts) error {
	meta, rules, runs := tx.Bucket([]byte("meta")), tx.Bucket([]byte("rules")), tx.Bucket([]byte("runs"))
	if meta == nil || rules == nil || runs == nil || string(meta.Get([]byte("schema"))) != "2" {
		return invalid
	}
	for _, name := range []string{"audit", "usage", "idempotency", "presets"} {
		if tx.Bucket([]byte(name)) == nil {
			return invalid
		}
	}
	if raw := meta.Get([]byte("settings")); raw != nil {
		var v struct {
			Enabled *bool `json:"scheduling_enabled"`
		}
		if json.Unmarshal(raw, &v) != nil || v.Enabled == nil {
			return invalid
		}
		q.SavedGlobalScheduling = v.Enabled
	}
	var timers map[string]bool
	if raw := meta.Get([]byte("explicit_rule_timers")); raw != nil {
		if json.Unmarshal(raw, &timers) != nil {
			return invalid
		}
	}
	for _, allowed := range timers {
		if allowed {
			q.ExplicitTimerPermissions++
		}
	}
	if err := rules.ForEach(func(key, raw []byte) error {
		var r struct {
			ID         string     `json:"id"`
			Enabled    bool       `json:"enabled"`
			Scheduling bool       `json:"scheduling_enabled"`
			Action     string     `json:"action_id"`
			Blocked    string     `json:"blocked_auth_id"`
			Pending    *struct{}  `json:"pending_schedule"`
			NextRun    *time.Time `json:"next_run"`
		}
		if json.Unmarshal(raw, &r) != nil || r.ID == "" || r.ID != string(key) {
			return invalid
		}
		q.Rules++
		if r.Pending != nil {
			q.PendingOccurrences++
		}
		if r.Enabled && r.Scheduling && r.Action == "" && r.Blocked == "" {
			q.SchedulableRules++
			if timers[r.ID] || q.SavedGlobalScheduling != nil && *q.SavedGlobalScheduling {
				q.AuthorizedTimers++
				if r.NextRun == nil || r.NextRun.IsZero() {
					q.TimersWithoutNextRun++
				} else if q.NextScheduledRun == nil || r.NextRun.Before(*q.NextScheduledRun) {
					next := *r.NextRun
					q.NextScheduledRun = &next
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := runs.ForEach(func(_, raw []byte) error {
		var v struct {
			Status       string `json:"status"`
			ActionStatus string `json:"action_status"`
		}
		if json.Unmarshal(raw, &v) != nil || v.Status == "" {
			return invalid
		}
		// A completed model response may still be authorizing or committing a disposition.
		if v.Status == "queued" || v.Status == "running" || strings.HasSuffix(v.ActionStatus, "_pending") {
			q.ActiveRuns++
		}
		return nil
	}); err != nil {
		return err
	}
	if err := meta.ForEach(func(k, raw []byte) error {
		disposition := bytes.HasPrefix(k, []byte("credential-disposition:"))
		hold := bytes.HasPrefix(k, []byte("credential-login:"))
		if !disposition && !hold {
			return nil
		}
		s, err := jsonState(raw)
		if err != nil {
			return err
		}
		if disposition && strings.HasSuffix(s, "_pending") {
			q.PendingDispositions++
		}
		if hold && (s == "preparing" || s == "verifying") {
			q.ReconciliationHolds++
		}
		return nil
	}); err != nil {
		return err
	}
	receipts := tx.Bucket([]byte("rule_commands_v1"))
	pending := tx.Bucket([]byte("rule_commands_pending_v1"))
	marker := string(meta.Get([]byte("rule_command_buckets_v1")))
	if receipts == nil {
		if pending != nil || marker != "" {
			return invalid
		}
		return nil
	}
	if marker != "" && marker != "rule_commands_v1" && marker != "rule_commands_pending_v1" ||
		marker == "rule_commands_pending_v1" && pending == nil {
		return invalid
	}
	if err := receipts.ForEach(func(key, raw []byte) error {
		s, err := jsonState(raw)
		if err != nil {
			return err
		}
		active := s == "accepted" || s == "running"
		if pending != nil && active != (pending.Get(key) != nil) {
			return invalid
		}
		if active {
			q.ActiveCommands++
		}
		return nil
	}); err != nil {
		return err
	}
	if pending != nil && q.ActiveCommands != pending.Stats().KeyN {
		return invalid
	}
	return nil
}

func inspectAccount(tx *bolt.Tx, a *accountCounts) error {
	meta, accounts, jobs := tx.Bucket([]byte("meta")), tx.Bucket([]byte("accounts")), tx.Bucket([]byte("jobs"))
	commands := tx.Bucket([]byte("idempotency"))
	if meta == nil || accounts == nil || jobs == nil || commands == nil || tx.Bucket([]byte("vault")) == nil ||
		string(meta.Get([]byte("schema"))) != "2" || len(meta.Get([]byte("hmac"))) != 32 {
		return invalid
	}
	if raw := meta.Get([]byte("account-settings")); raw != nil {
		var settings struct{ InspectionEnabled, AutoReloginEnabled bool }
		if gob.NewDecoder(bytes.NewReader(raw)).Decode(&settings) != nil {
			return invalid
		}
		a.InspectionEnabled, a.GlobalReloginEnabled = settings.InspectionEnabled, settings.AutoReloginEnabled
	}
	if err := accounts.ForEach(func(_, raw []byte) error {
		var v struct{ View struct{ AutoRelogin bool } }
		if gob.NewDecoder(bytes.NewReader(raw)).Decode(&v) != nil {
			return invalid
		}
		a.Accounts++
		if v.View.AutoRelogin {
			a.AccountReloginPermits++
		}
		return nil
	}); err != nil {
		return err
	}
	if err := jobs.ForEach(func(_, raw []byte) error {
		var v struct{ View struct{ Status string } }
		if gob.NewDecoder(bytes.NewReader(raw)).Decode(&v) != nil || v.View.Status == "" {
			return invalid
		}
		a.Jobs++
		switch v.View.Status {
		case "security_uncertain", "saved_not_adopted", "commit_unknown":
			a.UnconfirmedTerminalJobs++
		case "succeeded", "committed", "failed", "cancelled", "discarded", "expired", "interrupted", "interaction_required", "conflict":
		default: // Includes future, unknown states. They cannot establish a quiet snapshot.
			a.NonterminalJobs++
		}
		return nil
	}); err != nil {
		return err
	}
	batches := tx.Bucket([]byte("account-batches-v1"))
	marker := string(meta.Get([]byte("account_batch_buckets_v1")))
	if marker != "" && marker != "none" && marker != "account-batches-v1" && marker != "unconfirmed-conversions" {
		return invalid
	}
	if err := commands.ForEach(func(key, raw []byte) error {
		var v struct {
			BatchVersion uint8
			Pending      bool
			Fingerprint  string
		}
		if raw == nil || gob.NewDecoder(bytes.NewReader(raw)).Decode(&v) != nil || v.Fingerprint == "" {
			return invalid
		}
		if v.Pending {
			a.PendingCommands++
		}
		if v.BatchVersion != 0 && (v.BatchVersion != 1 || batches == nil || batches.Get(key) == nil) {
			return invalid
		}
		return nil
	}); err != nil {
		return err
	}
	if batches == nil {
		if marker != "" && marker != "none" {
			return invalid
		}
		return nil
	}
	active := batches.Bucket([]byte("active"))
	if active == nil {
		return invalid
	}
	held := batches.Bucket([]byte("unconfirmed-conversions"))
	if marker == "unconfirmed-conversions" && held == nil {
		return invalid
	}
	if err := batches.ForEach(func(k, raw []byte) error {
		if raw == nil {
			if bytes.Equal(k, []byte("active")) || bytes.Equal(k, []byte("unconfirmed-conversions")) {
				return nil
			}
			return invalid
		}
		var v struct {
			Status string
			Items  []struct{ Status, CommitRef string }
		}
		if gob.NewDecoder(bytes.NewReader(raw)).Decode(&v) != nil {
			return invalid
		}
		var link struct {
			BatchVersion uint8
			Fingerprint  string
		}
		command := commands.Get(k)
		if command == nil || gob.NewDecoder(bytes.NewReader(command)).Decode(&link) != nil || link.BatchVersion != 1 || link.Fingerprint == "" {
			return invalid
		}
		for _, row := range v.Items {
			if row.Status == "uncertain" && row.CommitRef != "" && (held == nil || !bytes.Equal(held.Get([]byte(row.CommitRef)), k)) {
				return invalid
			}
		}
		var live bool
		switch v.Status {
		case "accepted", "running", "cancelling":
			live = true
		case "completed", "cancelled", "failed", "interrupted", "reconciliation_required":
		default:
			return invalid
		}
		if live != (active.Get(k) != nil) {
			return invalid
		}
		if live {
			a.ActiveBatches++
		}
		return nil
	}); err != nil {
		return err
	}
	if active.Stats().KeyN != a.ActiveBatches {
		return invalid
	}
	if err := active.ForEach(func(key, raw []byte) error {
		if !bytes.Equal(raw, []byte{1}) || batches.Get(key) == nil {
			return invalid
		}
		return nil
	}); err != nil {
		return err
	}
	if held != nil {
		a.HeldConversions = held.Stats().KeyN
		if err := held.ForEach(func(_, key []byte) error {
			if key == nil || batches.Get(key) == nil {
				return invalid
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func inspect(quality, accounts string) (summary, error) {
	var s summary
	if err := snapshot(quality, func(tx *bolt.Tx) error { return inspectQuality(tx, &s.Quality) }); err != nil {
		return summary{}, invalid
	}
	if err := snapshot(accounts, func(tx *bolt.Tx) error { return inspectAccount(tx, &s.Account) }); err != nil {
		return summary{}, invalid
	}
	q, a := s.Quality, s.Account
	// Conservative even when a host configuration change reopens the global timer gate.
	// Uncertain terminal receipts are reported separately. They do not authorize execution.
	s.Quiet = q.SchedulableRules == 0 && q.PendingOccurrences == 0 && q.ActiveRuns == 0 &&
		q.ActiveCommands == 0 && q.PendingDispositions == 0 && q.ReconciliationHolds == 0 &&
		!a.InspectionEnabled && a.NonterminalJobs == 0 && a.ActiveBatches == 0 && a.PendingCommands == 0
	return s, nil
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--verify-8318-config" {
		var config struct {
			Server struct {
				Port int `yaml:"port"`
			} `yaml:"server"`
			OAuth struct {
				AuthDir string `yaml:"auth-dir"`
			} `yaml:"oauth"`
			Plugins struct {
				Dir     string `yaml:"dir"`
				Configs map[string]struct {
					DataDir string `yaml:"data_dir"`
				} `yaml:"configs"`
			} `yaml:"plugins"`
		}
		raw, err := os.ReadFile(os.Args[2])
		if err != nil || yaml.Unmarshal(raw, &config) != nil {
			fmt.Fprintln(os.Stderr, "8318 mounted paths could not be verified")
			os.Exit(1)
		}
		_, previous := config.Plugins.Configs["model-quality"]
		if previous || config.Server.Port != 8317 ||
			config.OAuth.AuthDir != "/data/auth" || config.Plugins.Dir != "/data/plugins" ||
			config.Plugins.Configs["credential-ops"].DataDir != "/data/plugin-data/credential-ops" {
			fmt.Fprintln(os.Stderr, "8318 mounted paths could not be verified")
			os.Exit(1)
		}
		fmt.Println(`{"verified":true,"container_port":8317,"plugin_data_dir":"/data/plugin-data/credential-ops"}`)
		return
	}
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "Usage: inspect-background COLD-QUALITY-COPY COLD-ACCOUNT-COPY")
		os.Exit(2)
	}
	result, err := inspect(os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cold snapshot unavailable or inconsistent. No aggregate result.")
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		os.Exit(1)
	}
}
