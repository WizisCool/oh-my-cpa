package updater

import (
	"context"
	"errors"
	"net/http"
	"sync"
)

// Manager is the control-plane interface implemented by the Docker HTTP client,
// the in-process NativeService, and the CompositeManager router.
type Manager interface {
	Status(ctx context.Context) (StatusResponse, error)
	Update(ctx context.Context, request UpdateRequest) (Job, error)
}

// Additional availability reasons reported when a dedicated secondary CPA updater
// (OMCPA_CPA_UPDATER_URL) cannot be reached or rejects credentials.
const (
	ReasonCPAUpdaterUnreachable = "cpa_updater_unreachable"
	ReasonCPAUpdaterRejected    = "cpa_updater_rejected"
)

// CompositeManager routes OMC updates to Primary and CPA updates to a dedicated
// secondary updater (for example: Docker OMC + host/remote native CPA, or native
// OMC + Docker/remote CPA).
type CompositeManager struct {
	Primary Manager
	CPA     Manager

	mu                  sync.Mutex
	lastAdmittedProduct string
	lastAdmittedJobID   string
}

// Status combines Primary's OMC state with CPA's state. A failure on the secondary
// CPA updater degrades only the CPA target rather than blocking OMC updates.
func (c *CompositeManager) Status(ctx context.Context) (StatusResponse, error) {
	if c.Primary == nil {
		return StatusResponse{}, ErrUnreachable
	}
	primary, err := c.Primary.Status(ctx)
	if err != nil {
		return StatusResponse{}, err
	}
	if c.CPA == nil {
		return primary, nil
	}

	cpaStatus, cpaErr := c.CPA.Status(ctx)
	var cpaTarget Target
	var cpaJob *Job
	var refused *RefusedError
	switch {
	case cpaErr == nil:
		found := false
		for _, target := range cpaStatus.Products {
			if target.Product == ProductCPA {
				cpaTarget = target
				found = true
				break
			}
		}
		if !found {
			cpaTarget = Target{Product: ProductCPA, Action: ActionUnavailable, Reason: ReasonCPAProcessNotFound}
		}
		cpaTarget.ProxyPullSupported = boolPtr(cpaStatus.ProxyPullSupported)
		cpaTarget.DirectPullSupported = boolPtr(cpaStatus.DirectPullSupported)
		cpaJob = cpaStatus.Job
	case errors.As(cpaErr, &refused):
		cpaTarget = Target{Product: ProductCPA, Action: ActionUnavailable, Reason: ReasonCPAUpdaterRejected}
	default:
		cpaTarget = Target{Product: ProductCPA, Action: ActionUnavailable, Reason: ReasonCPAUpdaterUnreachable}
	}

	merged := make([]Target, 0, len(primary.Products)+1)
	replaced := false
	for _, target := range primary.Products {
		if target.Product == ProductCPA {
			merged = append(merged, cpaTarget)
			replaced = true
		} else {
			if target.ProxyPullSupported == nil {
				target.ProxyPullSupported = boolPtr(primary.ProxyPullSupported)
			}
			if target.DirectPullSupported == nil {
				target.DirectPullSupported = boolPtr(primary.DirectPullSupported)
			}
			merged = append(merged, target)
		}
	}
	if !replaced {
		merged = append(merged, cpaTarget)
	}
	primary.Products = merged
	c.mu.Lock()
	lastProduct, lastJobID := c.lastAdmittedProduct, c.lastAdmittedJobID
	c.mu.Unlock()
	primary.Job = selectCompositeJob(primary.Job, cpaJob, lastProduct, lastJobID)
	return primary, nil
}

// Update routes one product to its owning updater while serializing cross-backend
// admission so OMC and CPA cannot start concurrently.
func (c *CompositeManager) Update(ctx context.Context, request UpdateRequest) (Job, error) {
	if c.Primary == nil {
		return Job{}, ErrUnreachable
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.CPA == nil || request.Product != ProductCPA {
		if c.CPA != nil {
			if status, err := c.CPA.Status(ctx); err == nil && status.Job != nil && !status.Job.IsFinished() {
				return Job{}, &RefusedError{Status: http.StatusConflict, Code: "busy", Message: ErrBusy.Error()}
			}
		}
		job, err := c.Primary.Update(ctx, request)
		if err == nil {
			c.lastAdmittedProduct = request.Product
			c.lastAdmittedJobID = job.ID
		}
		return job, err
	}
	if status, err := c.Primary.Status(ctx); err == nil && status.Job != nil && !status.Job.IsFinished() {
		return Job{}, &RefusedError{Status: http.StatusConflict, Code: "busy", Message: ErrBusy.Error()}
	}
	job, err := c.CPA.Update(ctx, request)
	if err == nil {
		c.lastAdmittedProduct = ProductCPA
		c.lastAdmittedJobID = job.ID
	}
	return job, err
}

func boolPtr(v bool) *bool { return &v }

func selectCompositeJob(primary, secondary *Job, lastProduct, lastJobID string) *Job {
	if primary == nil {
		return secondary
	}
	if secondary == nil {
		return primary
	}
	if !primary.IsFinished() && secondary.IsFinished() {
		return primary
	}
	if primary.IsFinished() && !secondary.IsFinished() {
		return secondary
	}
	// Prefer the most recently admitted job tracked locally so clock skew between
	// independent hosts cannot hide a newly completed job from the completion watcher.
	if lastJobID != "" {
		if primary.ID == lastJobID {
			return primary
		}
		if secondary.ID == lastJobID {
			return secondary
		}
	}
	if lastProduct == ProductCPA {
		return secondary
	}
	if lastProduct == ProductOMC {
		return primary
	}
	return selectLatestJob(primary, secondary)
}

func selectLatestJob(primary, secondary *Job) *Job {
	if primary == nil {
		return secondary
	}
	if secondary == nil {
		return primary
	}
	if !primary.IsFinished() && secondary.IsFinished() {
		return primary
	}
	if primary.IsFinished() && !secondary.IsFinished() {
		return secondary
	}
	if secondary.StartedAtMS > primary.StartedAtMS {
		return secondary
	}
	return primary
}
