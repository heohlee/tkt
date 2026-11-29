// The workflow builder edits the WHOLE definition in the browser and saves it in
// one POST (S8): the step cards are the definition, the hidden `definition`
// field is its serialization, and saving IS publishing (S3). Nothing on this
// page posts an intermediate edit, so there is no server draft, no replay queue
// and no structural action to guard: every edit is local until Save.
(() => {
  const form = document.querySelector("#workflow-form");
  if (!form) return;
  const list = form.querySelector("[data-workflow-steps]");
  const definitionInput = form.querySelector("[data-workflow-definition]");
  if (!list || !definitionInput) return;
  const copy = readCopy(form);
  const version = Number(form.dataset.workflowVersion || 0);
  const live = form.querySelector("[data-workflow-live]");
  const saveBar = form.querySelector("[data-workflow-save-bar]");
  const saveButton = form.querySelector("[data-workflow-save]");
  const saveText = form.querySelector("[data-workflow-save-text]");
  const emptyNote = form.querySelector("[data-workflow-empty]");
  const leaveDialog = document.querySelector("#workflow-leave-dialog");
  const blanks = {
    assign_to_desk: document.querySelector("#workflow-blank-assign"),
    form: document.querySelector("#workflow-blank-form"),
  };
  const blankField = document.querySelector("#workflow-blank-field");
  let uid = 0;
  let issueCount = Number(form.dataset.workflowIssues || 0);
  let pageIssues = Number(form.dataset.workflowPageIssues || 0);
  const usedKeys = new Set(
    Array.from(list.querySelectorAll("[data-workflow-field]"))
      .map((row) => row.dataset.fieldKey)
      .filter(Boolean),
  );
  let baseline = "";
  let dragging = null;
  let bypassBeforeUnload = false;
  let guardArmed = false;
  let leavingByBack = false;
  let pendingLeaveHref = null;
  let leaveReturnFocus = null;

  function readCopy(root) {
    try {
      return JSON.parse(root.dataset.workflowCopy || "{}") || {};
    } catch {
      return {};
    }
  }

  // The catalogue sentence is the server's, and the browser only substitutes the
  // one value it knows (a position or a count).
  function fill(message, value) {
    return String(message || "").replace("%s", String(value));
  }

  const cards = () => Array.from(list.querySelectorAll("[data-workflow-card]"));
  const onFinishValue = () =>
    form.querySelector("input[name='on_finish']:checked")?.value || "leave_open";

  // ==== Definition serialization ====
  // The wire format is ONE JSON array whose shape is the domain's own
  // definition, so the server parses it with the same decoder a stored version
  // uses: no per-step field names travel in this POST.
  function stepObject(card) {
    if (card.dataset.stepType === "assign_to_desk") {
      const desk = card.querySelector("[data-workflow-desk]");
      const strategy = card.querySelector("[data-workflow-strategy]:checked");
      return {
        type: "assign_to_desk",
        assign_to_desk: {
          desk_id: Number(desk?.value || 0),
          strategy: strategy?.value || "claim",
        },
      };
    }
    const actor = card.querySelector("[data-workflow-actor]:checked");
    const instructions = card.querySelector("[data-workflow-instructions]")?.value.trim() || "";
    const fields = Array.from(card.querySelectorAll("[data-workflow-field]")).map((row) => {
      const kind = row.querySelector("[data-workflow-field-kind]")?.value || "short_text";
      const field = {
        key: row.dataset.fieldKey || "",
        label: row.querySelector("[data-workflow-field-label]")?.value.trim() || "",
        kind,
        required: Boolean(row.querySelector("[data-workflow-field-required]")?.checked),
      };
      if (kind === "single_select") {
        field.options = (row.querySelector("[data-workflow-field-options-input]")?.value || "")
          .split("\n")
          .map((option) => option.trim())
          .filter(Boolean);
      }
      return field;
    });
    return {
      type: "form",
      form: { actor: actor?.value || "requester", instructions, fields },
    };
  }

  function serialize() {
    return JSON.stringify(cards().map(stepObject));
  }

  // Dirty compares the WHOLE page state, so choosing another ending setting is
  // an unsaved edit even though it travels outside the definition array. Two
  // page states are unsaved from the first paint: a refused save (422) renders
  // the operator's own submission, which the server did NOT store, and a category
  // that has never been saved is dirty as soon as it holds a step, because those
  // steps exist only here. An untouched empty builder holds nothing: there is
  // nothing to save and nothing for the leave guard to protect, so it is clean.
  function snapshot() {
    return JSON.stringify({ definition: JSON.parse(serialize()), onFinish: onFinishValue() });
  }

  const unsavedOnLoad = form.dataset.workflowUnsaved === "1";
  const isDirty = () =>
    unsavedOnLoad || (version === 0 && cards().length > 0) || snapshot() !== baseline;

  // ==== One-line summary of a collapsed card ====
  function summaryFor(card) {
    if (card.dataset.stepType === "assign_to_desk") {
      const desk = card.querySelector("[data-workflow-desk]");
      if (!desk || !desk.value) return copy.chooseDesk || "";
      const strategy = card.querySelector("[data-workflow-strategy]:checked");
      const strategyName = copy.strategyNames?.[strategy?.value] || "";
      // The option's visible text also states the desk's member count, so the
      // summary reads the desk name the option carries as data.
      const chosen = desk.selectedOptions[0];
      const deskName = (chosen?.dataset.deskName || chosen?.textContent || "").trim();
      return [deskName, strategyName].filter(Boolean).join(" · ");
    }
    const actor = card.querySelector("[data-workflow-actor]:checked");
    const actorName = copy.actorNames?.[actor?.value] || "";
    const fields = card.querySelectorAll("[data-workflow-field]").length;
    let detail = "";
    if (fields > 0) {
      detail = fill(fields === 1 ? copy.fieldCountOne : copy.fieldCountOther, fields);
      const required = card.querySelectorAll(
        "[data-workflow-field] [data-workflow-field-required]:checked",
      ).length;
      if (required > 0) {
        const requiredText = fill(
          required === 1 ? copy.requiredCountOne : copy.requiredCountOther,
          required,
        );
        detail = `${detail}, ${requiredText}`;
      }
    } else {
      const instructions = card.querySelector("[data-workflow-instructions]")?.value.trim() || "";
      detail = instructions || copy.noFields || "";
    }
    return [actorName, detail].filter(Boolean).join(" · ");
  }

  // ==== Rendering state that is not stored anywhere ====
  function renderState() {
    const definition = serialize();
    definitionInput.value = definition;
    const dirty = isDirty();
    const blocked = issueCount > 0;
    // Clean and never saved is the EMPTY builder: nothing is stored and nothing
    // is pending, so the bar has no version to call saved — no status text and no
    // saved dot. Removing the last step of a never-saved builder lands back here.
    const bare = !dirty && version === 0;
    if (saveBar)
      saveBar.dataset.state = blocked ? "blocked" : dirty ? "dirty" : bare ? "empty" : "saved";
    // Save is gated by two rules, in this order (L48). A clean editor has nothing
    // to publish, so pressing it there would create a version identical to the
    // live one. And while blocking findings the page ALREADY shows are on it
    // (the findings a refused save re-rendered), pressing Save only re-renders
    // the same page. The operator's first edit of the offending step clears that
    // step's line, and the bar re-enables Save on the same keystroke, so fixing
    // what the server named is always enough to retry. The refused page stays
    // DIRTY either way, so the leave guard still protects it.
    if (saveButton) saveButton.disabled = !dirty || blocked;
    if (saveText) {
      if (blocked) {
        saveText.textContent =
          issueCount === 1 ? copy.blockedOne || "" : fill(copy.blockedOther, issueCount);
      } else {
        // The clean state names the outcome only: the header already states who
        // saved the workflow, so the save bar never repeats it.
        saveText.textContent = bare ? "" : dirty ? copy.dirty : copy.saved;
      }
    }
    if (emptyNote) emptyNote.hidden = cards().length > 0;
    syncExitGuard();
  }

  function renumberField(card, row, index) {
    const label = row.querySelector("[data-workflow-field-label]");
    const kind = row.querySelector("[data-workflow-field-kind]");
    const options = row.querySelector("[data-workflow-field-options-input]");
    const caption = row.querySelector("[data-workflow-field-label-caption]");
    const kindCaption = row.querySelector("[data-workflow-field-kind-caption]");
    const optionsCaption = row.querySelector("[data-workflow-field-options-caption]");
    const remove = row.querySelector("[data-workflow-field-remove]");
    if (label) label.id = `${card.id}-field-${index}-label`;
    if (kind) kind.id = `${card.id}-field-${index}-kind`;
    if (options) options.id = `${card.id}-field-${index}-options`;
    if (caption) {
      caption.htmlFor = `${card.id}-field-${index}-label`;
      caption.textContent = fill(copy.fieldLabelIndex, index);
    }
    if (kindCaption) kindCaption.htmlFor = `${card.id}-field-${index}-kind`;
    // The caption reads "Type" for every row; the index stays in the control's
    // accessible name so a screen reader can still tell the rows apart.
    if (kind) kind.setAttribute("aria-label", fill(copy.fieldKindIndex, index));
    if (optionsCaption) optionsCaption.htmlFor = `${card.id}-field-${index}-options`;
    if (remove) remove.setAttribute("aria-label", fill(copy.fieldRemoveIndex, index));
  }

  function sync() {
    cards().forEach((card, index) => {
      const position = index + 1;
      const chip = card.querySelector("[data-workflow-position]");
      if (chip) chip.textContent = String(position);
      const summary = card.querySelector("[data-workflow-summary]");
      if (summary) summary.textContent = summaryFor(card);
      const up = card.querySelector('[data-workflow-move="up"]');
      const down = card.querySelector('[data-workflow-move="down"]');
      if (up) {
        up.disabled = index === 0;
        up.setAttribute("aria-label", fill(copy.moveUpIndex, position));
      }
      if (down) {
        down.disabled = index === cards().length - 1;
        down.setAttribute("aria-label", fill(copy.moveDownIndex, position));
      }
      const remove = card.querySelector("[data-workflow-remove]");
      if (remove) remove.setAttribute("aria-label", fill(copy.removeStepIndex, position));
      card.querySelectorAll("[data-workflow-field]").forEach((row, fieldIndex) => {
        renumberField(card, row, fieldIndex + 1);
      });
      // The fields helper explains the one case the empty list cannot: a person
      // step with no fields is a plain task. It follows the list of its own card,
      // so adding the first field drops it and removing the last brings it back.
      const fieldsHelp = card.querySelector("[data-workflow-fields-help]");
      if (fieldsHelp) {
        fieldsHelp.hidden = card.querySelectorAll("[data-workflow-field]").length > 0;
      }
    });
    renderState();
  }

  function announce(message) {
    if (!live || !message) return;
    live.textContent = "";
    window.setTimeout(() => {
      live.textContent = message;
    }, 0);
  }

  // ==== Cards ====
  function setOpen(card, open) {
    card.classList.toggle("is-open", open);
    card
      .querySelector("[data-workflow-toggle]")
      ?.setAttribute("aria-expanded", open ? "true" : "false");
    const body = card.querySelector("[data-workflow-body]");
    if (body) body.hidden = !open;
  }

  function openCard(card, { focus } = {}) {
    cards().forEach((other) => setOpen(other, other === card));
    if (!focus) return;
    const control =
      card.querySelector("[data-workflow-desk]") ||
      card.querySelector("[data-workflow-instructions]") ||
      card.querySelector("[data-workflow-toggle]");
    control?.focus({ preventScroll: false });
  }

  // The chevron is the disclosure control of its own card, so it has to fold it:
  // pressing the head of the open card closes that card, and opening another one
  // closes the card that was open. One card is open at a time, and no head is a
  // control that ignores its own press.
  function toggleCard(card) {
    if (card.classList.contains("is-open")) setOpen(card, false);
    else openCard(card, { focus: false });
  }

  // A refused save renders its findings beside the step that owns them. The
  // first edit of that step clears its line: the next save re-validates the
  // whole definition, so a stale finding must not keep blocking the bar.
  function clearIssues(card) {
    const error = card.querySelector("[data-workflow-card-error]");
    if (!error) return;
    // The bar counts FINDINGS, not steps: a card may carry several of them, and
    // the count drops by every line this card was showing.
    const cleared = error.children.length || 1;
    error.remove();
    card.classList.remove("has-error");
    card.dataset.issueState = "cleared";
    issueCount = Math.max(0, issueCount - cleared);
    card.querySelector("[data-workflow-toggle]")?.removeAttribute("aria-describedby");
  }

  // A finding that belongs to no single step (the ending setting, the document
  // itself) sits in the page banner, and it clears the same way: the browser can
  // only re-validate on the next save, so the first edit must release the block
  // instead of pinning Save on a finding the operator is already changing.
  function clearPageIssues() {
    if (pageIssues === 0) return;
    form.querySelector("[data-workflow-page-issues]")?.remove();
    issueCount = Math.max(0, issueCount - pageIssues);
    pageIssues = 0;
  }

  function cloneFrom(template, replacements = {}) {
    const holder = document.createElement("div");
    holder.innerHTML = String(template.innerHTML)
      .replaceAll("__uid__", `blank-${++uid}`)
      .replaceAll("__index__", replacements.index || "1");
    return holder.firstElementChild;
  }

  function addCard(kind) {
    const template = blanks[kind];
    if (!template) return;
    const card = cloneFrom(template);
    if (!card) return;
    list.append(card);
    clearIssues(card);
    openCard(card, { focus: true });
    sync();
    announce(copy.liveAdded || "");
  }

  function removeCard(card) {
    const all = cards();
    const index = all.indexOf(card);
    card.remove();
    clearIssues(card);
    const next = cards()[index] || cards()[index - 1];
    sync();
    if (next) {
      next.querySelector("[data-workflow-toggle]")?.focus({ preventScroll: true });
    } else {
      form.querySelector("[data-workflow-add]")?.focus({ preventScroll: true });
    }
    announce(copy.liveRemoved || "");
  }

  function moveCard(card, delta) {
    const all = cards();
    const index = all.indexOf(card);
    const target = index + delta;
    if (target < 0 || target >= all.length) return;
    if (delta < 0) list.insertBefore(card, all[target]);
    else list.insertBefore(card, all[target].nextSibling);
    sync();
    const button = card.querySelector(`[data-workflow-move="${delta < 0 ? "up" : "down"}"]`);
    if (button && !button.disabled) button.focus({ preventScroll: true });
    else card.querySelector("[data-workflow-toggle]")?.focus({ preventScroll: true });
    announce(fill(copy.liveMoved, target + 1));
  }

  // ==== Fields of a person step ====
  function nextFieldKey() {
    let n = usedKeys.size + 1;
    let key = `field_${n}`;
    while (usedKeys.has(key)) {
      n += 1;
      key = `field_${n}`;
    }
    usedKeys.add(key);
    return key;
  }

  function addField(card) {
    const rows = card.querySelector("[data-workflow-fields]");
    if (!rows || !blankField) return;
    const holder = document.createElement("div");
    holder.innerHTML = String(blankField.innerHTML).replaceAll("workflow-step-__uid__", card.id);
    const row = holder.firstElementChild;
    if (!row) return;
    row.dataset.fieldKey = nextFieldKey();
    rows.append(row);
    sync();
    row.querySelector("[data-workflow-field-label]")?.focus({ preventScroll: true });
    announce(copy.liveFieldAdded || "");
  }

  function removeField(row) {
    const card = row.closest("[data-workflow-card]");
    const rows = row.parentElement;
    const index = Array.from(rows.children).indexOf(row);
    row.remove();
    sync();
    const next = rows.children[index] || rows.children[index - 1];
    const target =
      next?.querySelector("[data-workflow-field-label]") ||
      card?.querySelector("[data-workflow-add-field]");
    target?.focus({ preventScroll: true });
    announce(copy.liveFieldRemoved || "");
  }

  function requiredLabel(kind) {
    return kind === "checkbox" ? copy.fieldMustBeTicked || "" : copy.fieldRequired || "";
  }

  function syncFieldKind(row) {
    const kind = row.querySelector("[data-workflow-field-kind]");
    const options = row.querySelector("[data-workflow-field-options]");
    const required = row.querySelector("[data-workflow-field-required-label]");
    const kindValue = kind?.value || "short_text";
    if (options) options.hidden = kindValue !== "single_select";
    if (required) required.textContent = requiredLabel(kindValue);
    const control = row.querySelector("[data-workflow-field-required]");
    if (control) control.setAttribute("aria-label", requiredLabel(kindValue));
  }

  // ==== Editing events ====
  form.addEventListener("click", (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (!target) return;
    const toggle = target.closest("[data-workflow-toggle]");
    if (toggle) {
      const card = toggle.closest("[data-workflow-card]");
      if (card) toggleCard(card);
      return;
    }
    const move = target.closest("[data-workflow-move]");
    if (move) {
      const card = move.closest("[data-workflow-card]");
      if (card) moveCard(card, move.dataset.workflowMove === "up" ? -1 : 1);
      return;
    }
    const remove = target.closest("[data-workflow-remove]");
    if (remove) {
      const card = remove.closest("[data-workflow-card]");
      if (card) removeCard(card);
      return;
    }
    const add = target.closest("[data-workflow-add]");
    if (add) {
      addCard(add.dataset.workflowAdd);
      return;
    }
    const addFieldButton = target.closest("[data-workflow-add-field]");
    if (addFieldButton) {
      const card = addFieldButton.closest("[data-workflow-card]");
      if (card) addField(card);
      return;
    }
    const removeFieldButton = target.closest("[data-workflow-field-remove]");
    if (removeFieldButton) {
      const row = removeFieldButton.closest("[data-workflow-field]");
      if (row) removeField(row);
    }
  });

  const onEdit = (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (!target || target.closest("[data-workflow-discard]")) return;
    clearPageIssues();
    const card = target.closest("[data-workflow-card]");
    if (card) clearIssues(card);
    const row = target.closest("[data-workflow-field]");
    if (row) syncFieldKind(row);
    sync();
  };
  form.addEventListener("input", onEdit);
  form.addEventListener("change", onEdit);

  // Alt+ArrowUp/Down moves the focused step: the keyboard alternative to the
  // pointer drag, next to the per-card Move up/Move down controls.
  form.addEventListener("keydown", (event) => {
    if (!event.altKey || (event.key !== "ArrowUp" && event.key !== "ArrowDown")) return;
    const card =
      event.target instanceof Element ? event.target.closest("[data-workflow-card]") : null;
    if (!card) return;
    event.preventDefault();
    moveCard(card, event.key === "ArrowUp" ? -1 : 1);
  });

  // The save IS a navigation: the beforeunload guard must not turn it into a
  // browser leave prompt. A refused save (422/409) lands on a freshly rendered
  // page, so nothing is lost by letting this navigation through.
  form.addEventListener("submit", () => {
    bypassBeforeUnload = true;
    definitionInput.value = serialize();
  });

  // ==== Drag reorder ====
  // Dragging starts only from the card's grip, so selecting, editing and the
  // per-card buttons keep working. The drop rewrites the DOM order, which is the
  // definition order, so the next serialization already carries it.
  document.addEventListener("dragstart", (event) => {
    const handle =
      event.target instanceof Element ? event.target.closest("[data-workflow-drag]") : null;
    const card = handle?.closest("[data-workflow-card]");
    if (!card || !event.dataTransfer) return;
    dragging = card;
    card.classList.add("is-dragging");
    event.dataTransfer.effectAllowed = "move";
    event.dataTransfer.setData("text/plain", "workflow-step");
    // The grip is the draggable element; show the whole card under the pointer.
    event.dataTransfer.setDragImage(card, 16, 16);
  });
  document.addEventListener("dragover", (event) => {
    if (!dragging) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
    const over =
      event.target instanceof Element ? event.target.closest("[data-workflow-card]") : null;
    if (!over || over === dragging) return;
    const rect = over.getBoundingClientRect();
    const after = event.clientY > rect.top + rect.height / 2;
    list.insertBefore(dragging, after ? over.nextSibling : over);
    sync();
  });
  const finishDrag = () => {
    if (!dragging) return;
    const card = dragging;
    dragging = null;
    card.classList.remove("is-dragging");
    sync();
    card.querySelector("[data-workflow-toggle]")?.focus({ preventScroll: true });
    announce(fill(copy.liveMoved, cards().indexOf(card) + 1));
  };
  document.addEventListener("drop", (event) => {
    if (!dragging) return;
    event.preventDefault();
    finishDrag();
  });
  document.addEventListener("dragend", finishDrag);

  // ==== Discard ====
  // Discard loads the stored definition again, and the server render IS it, so
  // going back to it needs no client-side copy of the baseline markup. It is a
  // GET of this page and never a reload: a refused save (422, and the 409
  // conflict) renders ON the POST response, and reloading that document
  // resubmits the POST and answers with the same page it was already showing.
  document.addEventListener("click", (event) => {
    const discard =
      event.target instanceof Element ? event.target.closest("[data-workflow-discard]") : null;
    if (!discard) return;
    event.preventDefault();
    bypassBeforeUnload = true;
    window.location.replace(window.location.pathname + window.location.search);
  });

  // ==== Exit guards for unsaved workflow edits ====
  // Same-tab link clicks and browser Back ask through the in-app leave dialog;
  // reload and tab close use the browser's own beforeunload prompt only. One
  // guard, one dirty rule: the same serialization Save submits.
  const guardActive = () => isDirty();
  const syncExitGuard = () => {
    if (guardActive()) {
      if (!guardArmed) {
        guardArmed = true;
        history.pushState({ workflowGuard: true }, "", location.href);
      }
      return;
    }
    // A save or a reverted edit clears the guard: the sentinel entry is dropped
    // silently so Back leaves the page instead of stopping on a state change.
    if (guardArmed) {
      guardArmed = false;
      if (history.state?.workflowGuard) history.back();
    }
  };
  const leaveByBack = () => {
    bypassBeforeUnload = true;
    leavingByBack = true;
    history.back();
  };
  window.addEventListener("beforeunload", (event) => {
    if (!guardActive() || bypassBeforeUnload) return;
    bypassBeforeUnload = false;
    event.preventDefault();
    event.returnValue = "";
  });
  window.addEventListener("pageshow", () => {
    bypassBeforeUnload = false;
    leavingByBack = false;
  });
  window.addEventListener("popstate", (event) => {
    if (leavingByBack) {
      history.back();
      return;
    }
    if (event.state?.workflowGuard) return;
    if (!guardActive() || bypassBeforeUnload) return;
    history.pushState({ workflowGuard: true }, "", location.href);
    if (leaveDialog?.open) return;
    pendingLeaveHref = null;
    leaveReturnFocus = document.activeElement;
    leaveDialog?.showModal();
  });
  document.addEventListener(
    "click",
    (event) => {
      if (
        event.defaultPrevented ||
        event.button !== 0 ||
        event.metaKey ||
        event.ctrlKey ||
        event.shiftKey ||
        event.altKey
      ) {
        return;
      }
      const anchor = event.target instanceof Element ? event.target.closest("a[href]") : null;
      if (!anchor) return;
      if (anchor.target && anchor.target !== "_self") return;
      if (anchor.hasAttribute("download")) return;
      if (anchor.closest("[hx-get],[hx-post],[hx-put],[hx-patch],[hx-delete]")) return;
      const href = anchor.getAttribute("href") || "";
      if (!href || href.startsWith("#")) return;
      let url;
      try {
        url = new URL(anchor.href);
      } catch {
        return;
      }
      if (url.origin !== location.origin) return;
      if (url.pathname === location.pathname && url.search === location.search) return;
      if (!guardActive() || bypassBeforeUnload) return;
      event.preventDefault();
      pendingLeaveHref = href;
      leaveReturnFocus = document.activeElement;
      leaveDialog?.showModal();
    },
    true,
  );
  document.addEventListener("click", (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (!target) return;
    if (target.closest("[data-workflow-leave-stay]")) {
      event.preventDefault();
      pendingLeaveHref = null;
      leaveDialog?.close("stay");
    } else if (target.closest("[data-workflow-leave-discard]")) {
      event.preventDefault();
      const href = pendingLeaveHref;
      pendingLeaveHref = null;
      leaveDialog?.close("discard");
      if (href) {
        bypassBeforeUnload = true;
        window.location.assign(href);
      } else {
        leaveByBack();
      }
    }
  });
  document.addEventListener("close", (event) => {
    if (event.target !== leaveDialog) return;
    pendingLeaveHref = null;
    const focusTarget = leaveReturnFocus;
    leaveReturnFocus = null;
    if (focusTarget instanceof Element && focusTarget.isConnected) {
      focusTarget.focus({ preventScroll: true });
    }
  });

  // ==== Initial state ====
  baseline = snapshot();
  sync();
  document.addEventListener("visibilitychange", syncExitGuard);
})();
