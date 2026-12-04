package httpadapter

import (
	"html"
	"net/http"
	"strings"
	"testing"
)

// The builder's browser asset owns the whole editing model, and no Go test can
// drive it: E2E proves the journeys. These pins freeze the mechanism those
// journeys depend on — one serialization, one dirty rule, one save path — and
// guard against the legacy engine creeping back in.

func TestWorkflowAssetSerializesTheWholeDefinition(t *testing.T) {
	h := newHarness(t)
	asset := h.get(t, "/static/workflow.js", false)
	if asset.Code != http.StatusOK {
		t.Fatalf("workflow asset status = %d, want 200", asset.Code)
	}
	body := asset.Body.String()

	for _, want := range []string{
		// The definition the page posts is derived from the cards, in order.
		`const cards = () => Array.from(list.querySelectorAll("[data-workflow-card]"))`,
		"function stepObject(card)",
		`type: "assign_to_desk"`,
		`type: "form"`,
		"function serialize()",
		"definitionInput.value = serialize()",
		// Dirty compares the same serialization the save submits, plus the
		// ending setting, which lives outside the definition array.
		"function snapshot()",
		"definition: JSON.parse(serialize()), onFinish: onFinishValue()",
		"const isDirty = () =>\n    unsavedOnLoad || (version === 0 && cards().length > 0) || snapshot() !== baseline",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the definition editor must keep %q, got: %.2000s", want, body)
		}
	}
	// The legacy server-draft engine is gone, not merely unused: no structural
	// action set, no replay queue and no htmx request machinery on this page.
	for _, gone := range []string{"STRUCTURAL_ACTIONS", "replayStructural", "captureBaseline", "htmx.ajax", "dirty-dialog"} {
		if strings.Contains(body, gone) {
			t.Errorf("the legacy builder engine must be gone, found %q", gone)
		}
	}
}

func TestWorkflowAssetEditingAnnouncesAndMovesFocus(t *testing.T) {
	h := newHarness(t)
	body := h.get(t, "/static/workflow.js", false).Body.String()
	for _, want := range []string{
		// Live announcements for add, move and remove.
		"announce(copy.liveAdded",
		"announce(fill(copy.liveMoved",
		"announce(copy.liveRemoved",
		// Focus lands on the new card's first control, the moved card's control
		// and the next card after a removal.
		"openCard(card, { focus: true })",
		"next.querySelector(\"[data-workflow-toggle]\")?.focus",
		"row.querySelector(\"[data-workflow-field-label]\")?.focus",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the editor must keep %q, got: %.2000s", want, body)
		}
	}
}

func TestWorkflowAssetDragAndKeyboardReorder(t *testing.T) {
	h := newHarness(t)
	body := h.get(t, "/static/workflow.js", false).Body.String()
	for _, want := range []string{
		// Dragging starts from the grip and rewrites the DOM order, which is the
		// definition order.
		`event.target.closest("[data-workflow-drag]")`,
		"event.clientY",
		"rect.top + rect.height / 2",
		"list.insertBefore(dragging, after ? over.nextSibling : over)",
		// Alt+Arrow is the keyboard alternative to the pointer drag, next to the
		// per-card Move up/Move down controls.
		"event.altKey",
		`event.key !== "ArrowUp" && event.key !== "ArrowDown"`,
		"function moveCard(card, delta)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the reorder contract must keep %q, got: %.2000s", want, body)
		}
	}
	for _, gone := range []string{"clientX", "scrollLeft", "offsetLeft"} {
		if strings.Contains(body, gone) {
			t.Errorf("the builder is vertical; found %q", gone)
		}
	}
}

func TestWorkflowAssetGuardsUnsavedEdits(t *testing.T) {
	h := newHarness(t)
	body := h.get(t, "/static/workflow.js", false).Body.String()
	for _, want := range []string{
		`window.addEventListener("beforeunload"`,
		`window.addEventListener("popstate"`,
		`leaveDialog?.showModal()`,
		`data-workflow-leave-stay`,
		`data-workflow-leave-discard`,
		// Saving IS a navigation, so the guard must not turn Save into a browser
		// leave prompt; a refused save still lands on a freshly rendered page.
		"bypassBeforeUnload = true",
		"function snapshot()",
		// Discard loads the server's version again; the page render IS the baseline.
		// It is a GET of this URL and never a reload: a refused save renders ON the
		// POST response, so reloading that document resubmits the POST and hands
		// back the page it was already showing.
		`data-workflow-discard`,
		"window.location.replace(window.location.pathname + window.location.search)",
		// Leaving through a link follows THAT link, not merely the previous entry.
		"pendingLeaveHref = href",
		"window.location.assign(href)",
		// The guard's one dirty rule is the script's own, not the header badge's:
		// the save bar states the dirty state, so the header pill is gone.
		"const guardActive = () => isDirty()",
		// Clean and never saved is the EMPTY builder: it has no version to call
		// saved, so the bar carries no status text at all.
		`saveText.textContent = bare ? "" : dirty ? copy.dirty : copy.saved`,
		`const bare = !dirty && version === 0`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the unsaved-edit guard must keep %q", want)
		}
	}
	for _, gone := range []string{"data-workflow-dirty", "dirtyBadge"} {
		if strings.Contains(body, gone) {
			t.Errorf("the header dirty pill is gone, found %q", gone)
		}
	}
	// A reload is not a discard on a page whose response came from the POST: it
	// resubmits that POST and answers with the same refused page.
	if strings.Contains(body, "window.location.reload()") {
		t.Error("Discard must load the stored definition again with a GET, not reload the POST response")
	}
}

// TestWorkflowAssetFoldsTheOpenCardFromItsOwnToggle pins the disclosure control
// the chevron drives: pressing the head of the OPEN card folds it. Opening a
// card still folds the one that was open, so exactly one card is open at a time,
// and the control on its head is never a no-op.
func TestWorkflowAssetFoldsTheOpenCardFromItsOwnToggle(t *testing.T) {
	h := newHarness(t)
	body := h.get(t, "/static/workflow.js", false).Body.String()
	for _, want := range []string{
		"function toggleCard(card)",
		`if (card.classList.contains("is-open")) setOpen(card, false);`,
		"toggleCard(card);",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the card head must fold its own card, missing %q, got: %.2000s", want, body)
		}
	}
}

// TestWorkflowAssetFollowsTheFieldsAndTheSaveState pins the two live states the
// server cannot keep current (L21): the fields helper belongs to a step with no
// fields, and Save is reachable only while the editor holds an unsaved edit.
func TestWorkflowAssetFollowsTheFieldsAndTheSaveState(t *testing.T) {
	h := newHarness(t)
	body := h.get(t, "/static/workflow.js", false).Body.String()
	for _, want := range []string{
		// The helper follows the field list of its own card, so adding the first
		// field drops it and removing the last one brings it back with no reload.
		`const fieldsHelp = card.querySelector("[data-workflow-fields-help]")`,
		`fieldsHelp.hidden = card.querySelectorAll("[data-workflow-field]").length > 0`,
		// Save is gated by the dirty rule and the blocking findings the page already
		// shows (L48): clean means nothing to publish, and a shown finding means the
		// same save only re-renders the same page. The first edit clears a finding
		// and re-enables Save, so the operator can always retry after fixing it.
		`const saveButton = form.querySelector("[data-workflow-save]")`,
		`saveButton.disabled = !dirty || blocked`,
		// A card may carry several findings, and the bar counts findings, not steps.
		`const cleared = error.children.length || 1`,
		`issueCount = Math.max(0, issueCount - cleared)`,
		// A finding that belongs to no single step sits in the page banner and is
		// released by the same first edit.
		`function clearPageIssues()`,
		`clearPageIssues();`,
		// A refused save (422) re-renders the operator's own submission, which the
		// server did not store: the page is dirty from the first paint, so Save is
		// offered and the leave guard arms until a save or a Discard.
		`const unsavedOnLoad = form.dataset.workflowUnsaved === "1"`,
		// A category with no saved version is dirty only once it HOLDS a step: an
		// untouched empty builder holds nothing to save and nothing to guard, so it
		// must not prompt on the first navigation away. The formatter breaks the
		// arrow body onto its own line, so the pinned text is the shipped shape.
		"const isDirty = () =>\n    unsavedOnLoad || (version === 0 && cards().length > 0) || snapshot() !== baseline",
		// Clean and never saved is the EMPTY builder: it has no version to call
		// saved, so the bar carries no status text at all. Removing the last step
		// of a never-saved builder lands back here with no reload.
		`saveText.textContent = bare ? "" : dirty ? copy.dirty : copy.saved`,
		// The bar's state follows the same rule: the empty state has no saved dot
		// to show, and no reload is needed to reach it.
		`saveBar.dataset.state = blocked ? "blocked" : dirty ? "dirty" : bare ? "empty" : "saved"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the live builder state must keep %q, got: %.2000s", want, body)
		}
	}
}

// TestWorkflowBuilderSerializationIsTheDomainWireFormat keeps the template and
// the browser script honest about the JSON the server parses: the hidden field
// carries the domain definition and nothing else.
func TestWorkflowBuilderSerializationIsTheDomainWireFormat(t *testing.T) {
	body := html.UnescapeString(renderGolden(t, "category_workflow", "", mobileBuilderPageData(), false))
	for _, want := range []string{
		`name="definition" value="[`,
		`"type":"assign_to_desk"`,
		`"assign_to_desk":{"desk_id":1,"strategy":"least_loaded"}`,
		`name="expected_version"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the builder payload must contain %q, got: %.3000s", want, body)
		}
	}
}
