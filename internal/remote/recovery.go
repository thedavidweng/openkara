package remote

import (
	"context"
	"errors"

	"github.com/thedavidweng/openkara/internal/model"
)

// RecoveryHooks supplies the repository-specific pieces startup recovery
// cannot know on its own. Completion is a callback because only the service
// knows how to update repository state, retain bases and clear the outbox.
type RecoveryHooks struct {
	ProviderForOperation func(context.Context, OperationRow) (StorageProvider, error)
	CompletePublication  func(context.Context, OperationRow, CommittedSnapshot) error
	ResumeOperation      func(context.Context, OperationRow) error
}

// ReconcileStartupOperations makes interrupted operations explicit and
// idempotent. Operations interrupted before their manifest CAS are returned
// to pending; operations whose manifest already carries their operation id
// are completed through the same path a normal successful CAS would use.
func ReconcileStartupOperations(ctx context.Context, control *ControlDB, hooks RecoveryHooks) error {
	operations, err := control.ListRecoverableOperations(ctx)
	if err != nil {
		return err
	}
	for _, operation := range operations {
		if terminalOperationState(operation.State) {
			continue
		}
		if operation.Kind == model.RemoteOperationPublish && hooks.ProviderForOperation != nil && hooks.CompletePublication != nil {
			provider, providerErr := hooks.ProviderForOperation(ctx, operation)
			if providerErr == nil {
				probe, readErr := readManifest(ctx, provider)
				if readErr == nil && probe.Manifest != nil && probe.Manifest.OperationID == operation.OperationID && (operation.ExpectedGeneration == nil || probe.Manifest.Generation > *operation.ExpectedGeneration) {
					snapshot := snapshotFromManifest(probe.Manifest, probe.Revision)
					if err := hooks.CompletePublication(ctx, operation, snapshot); err != nil {
						return err
					}
					continue
				}
			}
		}
		switch operation.State {
		case model.RemoteOperationRunning, model.RemoteOperationRetryWait, model.RemoteOperationCommitting, model.RemoteOperationVerifying:
			operation.State = model.RemoteOperationPending
			operation.ErrorCode = nil
			operation.ErrorDetail = nil
			if err := control.UpdateOperation(ctx, operation); err != nil {
				return err
			}
		}
	}
	return nil
}

// ResumePendingOperations replays durable operations in creation order. It
// intentionally returns on the first failure: later operations may depend on
// the earlier repository generation.
func ResumePendingOperations(ctx context.Context, control *ControlDB, resume func(context.Context, OperationRow) error) error {
	operations, err := control.ListRecoverableOperations(ctx)
	if err != nil {
		return err
	}
	for _, operation := range operations {
		if operation.State != model.RemoteOperationPending && operation.State != model.RemoteOperationPrepared {
			continue
		}
		if err := resume(ctx, operation); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			return err
		}
	}
	return nil
}
