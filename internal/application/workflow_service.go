package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/heohlee/tkt/internal/domain"
)

// ErrVersionConflict reports that a guarded workflow write was refused because
// the category's current version is not the one the writer expected (S3): a save
// that landed while this tab was editing. The store returns it from SaveVersion;
// the HTTP layer recognizes it to render the refusal instead of overwriting the
// newer version. A refused write changes nothing.
var ErrVersionConflict = errors.New("workflow version conflict")

// WorkflowBuilder is what the builder reads: the current authored definition
// with the facts a save must carry back. VersionNo is the version the save is
// based on (0 when the category has none yet, which is the correct expectation
// for the first save). SavedBy/SavedAt describe that version.
type WorkflowBuilder struct {
	CategoryID int64
	VersionNo  int64
	OnFinish   domain.OnFinish
	Workflow   domain.WorkflowDefinition
	SavedBy    string
	SavedAt    time.Time
}

type WorkflowService struct{ store WorkflowStore }

func NewWorkflowService(store WorkflowStore) *WorkflowService { return &WorkflowService{store: store} }

func (s *WorkflowService) requireManage(actor domain.User) error {
	if !NewPolicy().Capabilities(actor.Role).Require(CapManageCategories) {
		return domain.NewForbiddenError("category management is not permitted")
	}
	return nil
}

func canonicalBytes(workflow domain.WorkflowDefinition) ([]byte, error) {
	if workflow == nil {
		workflow = domain.WorkflowDefinition{}
	}
	return workflow.MarshalCanonical()
}

// GetForBuilder returns the category's current version for the builder: its
// authored steps, its on-finish setting, the version number a save must carry
// back, and who saved it. A category with no saved version answers an empty
// definition at version 0 with the neutral on-finish setting, which is the truth
// the builder edits from.
func (s *WorkflowService) GetForBuilder(ctx context.Context, actor domain.User, categoryID int64) (WorkflowBuilder, error) {
	if err := s.requireManage(actor); err != nil {
		return WorkflowBuilder{}, err
	}
	versions, ok := s.store.(WorkflowVersionStore)
	if !ok {
		return WorkflowBuilder{}, errors.New("workflow store cannot resolve a saved version")
	}
	current, err := versions.GetCurrentVersion(ctx, categoryID)
	if err != nil {
		return WorkflowBuilder{}, err
	}
	if current == nil {
		return WorkflowBuilder{CategoryID: categoryID, OnFinish: domain.OnFinishLeaveOpen, Workflow: domain.WorkflowDefinition{}}, nil
	}
	return WorkflowBuilder{
		CategoryID: categoryID,
		VersionNo:  current.VersionNo,
		OnFinish:   current.OnFinish,
		Workflow:   current.Workflow,
		SavedBy:    current.PublishedByName,
		SavedAt:    current.PublishedAt,
	}, nil
}

// SaveVersion is the ONE authoring write and it IS publishing (S3): a valid
// definition becomes a new immutable version that new tickets run on, while the
// tickets already created stay pinned to the version they were created with.
//
// expectedVersionNo is the version number the editor was looking at — 0 when the
// category had none. A save whose expectation no longer matches the stored one
// is refused with ErrVersionConflict and writes NOTHING, so two editors can never
// silently overwrite each other. Every finding (shape and desk facts) blocks the
// save and is returned for the builder to render; a refused save writes NOTHING.
func (s *WorkflowService) SaveVersion(ctx context.Context, actor domain.User, categoryID int64, workflow domain.WorkflowDefinition, onFinish domain.OnFinish, expectedVersionNo int64) (int64, []domain.WorkflowValidationIssue, error) {
	if err := s.requireManage(actor); err != nil {
		return 0, nil, err
	}
	if !onFinish.Valid() {
		return 0, []domain.WorkflowValidationIssue{{
			Step: 1, Field: "on_finish", Key: "error.workflow.on_finish", Args: []any{string(onFinish)},
			Message: fmt.Sprintf("unknown on-finish setting %q", onFinish),
		}}, nil
	}
	b, err := canonicalBytes(workflow)
	if err != nil {
		return 0, []domain.WorkflowValidationIssue{{Step: 1, Field: "steps", Message: err.Error()}}, nil
	}
	by := actor.ID
	return s.store.SaveVersion(ctx, categoryID, b, onFinish, expectedVersionNo, &by)
}

func (s *WorkflowService) ListSummaries(ctx context.Context, actor domain.User) ([]WorkflowSummary, error) {
	if err := s.requireManage(actor); err != nil {
		return nil, err
	}
	return s.store.ListSummaries(ctx)
}

// ListRequesterSummaries is ListSummaries for the REQUESTER-facing surfaces —
// the ticket picker and the create form's category select. Those pages must not
// demand an operator capability, and they must not answer "can this category be
// used?" from a different rule either: the admin's categories screen and the
// requester's picker read the same computation, so they cannot disagree about a
// category's state.
//
// It is deliberately not a rename of ListAvailableCategories, which answers a
// narrower question ("is a version saved?") for the form's select. That narrower
// rule still lets a saved-but-unrunnable category be chosen there, which the
// create guard refuses with 409 — see issue #239.
func (s *WorkflowService) ListRequesterSummaries(ctx context.Context) ([]WorkflowSummary, error) {
	return s.store.ListSummaries(ctx)
}

func (s *WorkflowService) ListAvailableCategories(ctx context.Context) ([]domain.Category, error) {
	return s.store.ListAvailableCategories(ctx)
}

// Clone reuses a workflow (S3): it copies the source category's current version —
// its steps AND its on-finish setting — into a NEW version of the target, through
// the same guarded save. The target keeps every version it had; nothing is
// overwritten, and the clone is a save like any other, so its desks are validated
// on the way in and a concurrent editor of the target is not silently discarded
// (the save is refused with ErrVersionConflict and writes nothing).
//
// The published-version reads are composed from the existing WorkflowVersionStore
// method rather than a new port: the production sqlite workflowStore implements
// both ports on one value, and the optional-capability type assertion is this
// codebase's established discovery pattern. A store that cannot resolve versions
// fails closed instead of guessing.
func (s *WorkflowService) Clone(ctx context.Context, actor domain.User, sourceCategoryID, targetCategoryID int64) error {
	if err := s.requireManage(actor); err != nil {
		return err
	}
	versions, ok := s.store.(WorkflowVersionStore)
	if !ok {
		return errors.New("workflow store cannot resolve a saved version")
	}
	source, err := versions.GetCurrentVersion(ctx, sourceCategoryID)
	if err != nil {
		return err
	}
	if source == nil {
		return &domain.ValidationError{Field: "source_category_id", Message: "the source category has no published workflow to clone", Key: "error.clone_source_unpublished"}
	}
	target, err := versions.GetCurrentVersion(ctx, targetCategoryID)
	if err != nil {
		return err
	}
	var expected int64
	if target != nil {
		expected = target.VersionNo
	}
	_, issues, err := s.SaveVersion(ctx, actor, targetCategoryID, source.Workflow, source.OnFinish, expected)
	if err != nil {
		return err
	}
	if len(issues) > 0 {
		key := issues[0].Key
		if key == "" {
			key = "error.workflow_invalid"
		}
		return &domain.ValidationError{Field: "steps", Message: issues[0].Message, Key: key, Args: issues[0].Args}
	}
	return nil
}
