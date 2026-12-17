package truenas

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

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

	// If TrueNAS returned a numeric job ID rather than the completed result,
	// wait for the job to finish via core.job_wait.
	var jobID int64
	if err := json.Unmarshal(raw, &jobID); err == nil && jobID > 0 {
		raw, err = c.Call(ctx, "core.job_wait", jobID)
		if err != nil {
			return fmt.Errorf("waiting for unlock job %d: %w", jobID, err)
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
