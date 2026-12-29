package updater

import (
	"context"
	"errors"
	"net/http"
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
			merged = append(merged, target)
		}
	}
	if !replaced {
		merged = append(merged, cpaTarget)
	}
	primary.Products = merged
	primary.Job = selectLatestJob(primary.Job, cpaJob)
	return primary, nil
}

// Update routes one product to its owning updater while preventing concurrent
// updates across the primary and secondary updaters.
func (c *CompositeManager) Update(ctx context.Context, request UpdateRequest) (Job, error) {
	if c.Primary == nil {
		return Job{}, ErrUnreachable
	}
	if c.CPA == nil || request.Product != ProductCPA {
		if c.CPA != nil {
			if status, err := c.CPA.Status(ctx); err == nil && status.Job != nil && !status.Job.IsFinished() {
				return Job{}, &RefusedError{Status: http.StatusConflict, Code: "busy", Message: ErrBusy.Error()}
			}
		}
		return c.Primary.Update(ctx, request)
	}
	if status, err := c.Primary.Status(ctx); err == nil && status.Job != nil && !status.Job.IsFinished() {
		return Job{}, &RefusedError{Status: http.StatusConflict, Code: "busy", Message: ErrBusy.Error()}
	}
	return c.CPA.Update(ctx, request)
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
