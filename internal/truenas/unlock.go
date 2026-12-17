package truenas

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ablack/truenas-zfs-unlocker/internal/config"
)

// Status describes the outcome of checking/unlocking a single dataset.
type Status string

const (
	StatusAlreadyUnlocked Status = "already_unlocked"
	StatusUnlocked        Status = "unlocked"
	StatusFailed          Status = "failed"
)

// UnlockResult holds the per-dataset result of EnsureUnlocked.
type UnlockResult struct {
	Dataset string
	Status  Status
	Err     error
}

type datasetInstance struct {
	ID     string `json:"id"`
	Locked bool   `json:"locked"`
}

type unlockPayload struct {
	KeyFile           bool                  `json:"key_file"`
	Recursive         bool                  `json:"recursive"`
	Force             bool                  `json:"force"`
	ToggleAttachments bool                  `json:"toggle_attachments"`
	Datasets          []unlockDatasetOption `json:"datasets"`
}

type unlockDatasetOption struct {
	Name       string `json:"name"`
	Passphrase string `json:"passphrase"`
}

type unlockResponse struct {
	Unlocked []string                   `json:"unlocked"`
	Failed   map[string]json.RawMessage `json:"failed"`
}

// EnsureUnlocked checks each dataset's lock state and unlocks any that are locked.
func (c *Client) EnsureUnlocked(ctx context.Context, datasets []config.Dataset) []UnlockResult {
	results := make([]UnlockResult, 0, len(datasets))
	for _, ds := range datasets {
		locked, err := c.isLocked(ctx, ds.Path)
		if err != nil {
			results = append(results, UnlockResult{
				Dataset: ds.Path,
				Status:  StatusFailed,
				Err:     fmt.Errorf("checking lock state: %w", err),
			})
			continue
		}
		if !locked {
			results = append(results, UnlockResult{
				Dataset: ds.Path,
				Status:  StatusAlreadyUnlocked,
			})
			continue
		}
		if err := c.unlockDataset(ctx, ds.Path, ds.Passphrase); err != nil {
			results = append(results, UnlockResult{
				Dataset: ds.Path,
				Status:  StatusFailed,
				Err:     err,
			})
			continue
		}
		results = append(results, UnlockResult{
			Dataset: ds.Path,
			Status:  StatusUnlocked,
		})
	}
	return results
}

func (c *Client) isLocked(ctx context.Context, datasetPath string) (bool, error) {
	raw, err := c.Call(ctx, "pool.dataset.get_instance", datasetPath)
	if err != nil {
		return false, err
	}
	var inst datasetInstance
	if err := json.Unmarshal(raw, &inst); err != nil {
		return false, fmt.Errorf("decoding dataset instance: %w", err)
	}
	return inst.Locked, nil
}

type jobEntry struct {
	ID     int64           `json:"id"`
	State  string          `json:"state"`
	Result json.RawMessage `json:"result"`
	Error  *string         `json:"error"`
}

func (c *Client) unlockDataset(ctx context.Context, datasetPath, passphrase string) error {
	opts := unlockPayload{
		KeyFile:           false,
		Recursive:         false,
		Force:             true,
		ToggleAttachments: true,
		Datasets: []unlockDatasetOption{
			{
				Name:       datasetPath,
				Passphrase: passphrase,
			},
		},
	}

	raw, err := c.Call(ctx, "pool.dataset.unlock", datasetPath, opts)
	if err != nil {
		return err
	}

	// TrueNAS 27.0 job methods return a numeric job ID; poll core.get_jobs
	// until the job completes and retrieve its result.
	var jobID int64
	if err := json.Unmarshal(raw, &jobID); err == nil && jobID > 0 {
		raw, err = c.waitForJob(ctx, jobID)
		if err != nil {
			return err
		}
		// If TrueNAS redacted the job result (null/empty), verify via get_instance.
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed == "null" {
			locked, checkErr := c.isLocked(ctx, datasetPath)
			if checkErr != nil {
				return fmt.Errorf("verifying unlock state after job %d: %w", jobID, checkErr)
			}
			if locked {
				return fmt.Errorf("dataset %q is still locked after unlock job %d succeeded", datasetPath, jobID)
			}
			return nil
		}
	}

	var res unlockResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("decoding unlock response: %w", err)
	}

	if len(res.Failed) > 0 {
		var msgs []string
		for name, detail := range res.Failed {
			msgs = append(msgs, fmt.Sprintf("%s: %s", name, extractFailureMessage(detail)))
		}
		slices.Sort(msgs)
		return fmt.Errorf("unlock failed (%s)", strings.Join(msgs, "; "))
	}

	if !slices.Contains(res.Unlocked, datasetPath) {
		return fmt.Errorf("dataset %q was not reported as unlocked", datasetPath)
	}

	return nil
}

func (c *Client) waitForJob(ctx context.Context, jobID int64) (json.RawMessage, error) {
	filter := []any{[]any{"id", "=", jobID}}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		raw, err := c.Call(ctx, "core.get_jobs", filter)
		if err != nil {
			return nil, fmt.Errorf("polling unlock job %d: %w", jobID, err)
		}

		var jobs []jobEntry
		if err := json.Unmarshal(raw, &jobs); err != nil {
			return nil, fmt.Errorf("decoding core.get_jobs response for job %d: %w", jobID, err)
		}
		if len(jobs) == 0 {
			return nil, fmt.Errorf("unlock job %d not found", jobID)
		}

		job := jobs[0]
		switch job.State {
		case "SUCCESS":
			return job.Result, nil
		case "FAILED", "ABORTED":
			msg := job.State
			if job.Error != nil && *job.Error != "" {
				msg = *job.Error
			}
			return nil, fmt.Errorf("unlock job %d %s: %s", jobID, strings.ToLower(job.State), msg)
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for unlock job %d: %w", jobID, ctx.Err())
		case <-ticker.C:
		}
	}
}

func extractFailureMessage(raw json.RawMessage) string {
	var obj struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && obj.Error != "" {
		return obj.Error
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		return s
	}
	return string(raw)
}
