/*
 * Row navigation for the ticket lists (issue #382, staff queue; issue #411,
 * requester list). The row's single link is the title; this makes the rest of
 * the row open the same ticket on a plain click, while leaving links, buttons,
 * form controls, text selections and modified clicks (new tab, context menu)
 * to the browser. It survives HTMX swaps of #tickets-screen because it listens
 * on the document.
 */
(() => {
  // Under 640px the four selects fold behind the Filters disclosure; the
  // server renders it open so a wide screen never hides a control. The
  // form's own requests swap only #queue-results (plus the tabs out of
  // band), so a change made while a request is in flight is never reset.
  const narrow = window.matchMedia("(max-width: 640px)");
  const foldFilters = () => {
    for (const details of document.querySelectorAll("details.queue-filters")) {
      if (narrow.matches && !details.dataset.userOpened) details.open = false;
    }
  };
  document.addEventListener(
    "toggle",
    (event) => {
      const details = event.target;
      if (
        details instanceof HTMLDetailsElement &&
        details.classList.contains("queue-filters") &&
        details.open
      ) {
        details.dataset.userOpened = "1";
      }
    },
    true,
  );
  foldFilters();
  document.addEventListener("htmx:afterSwap", foldFilters);

  // Back/Forward (issue #545): htmx restores the snapshot taken when the URL
  // was left, and a snapshot keeps the filter controls' markup from their last
  // full render, not the values chosen since. Re-read the restored URL so the
  // selects and the search box agree with it and with the chips; the sort
  // comes from the restored list, which carries the effective order (the
  // stored default when the URL names none). No event fires, so no request.
  document.addEventListener("htmx:historyRestore", () => {
    const form = document.getElementById("queue-filters");
    if (!(form instanceof HTMLFormElement)) return;
    const params = new URLSearchParams(window.location.search);
    const sort = document.getElementById("ticket-list")?.dataset.sort ?? "newest";
    for (const control of form.querySelectorAll('select[name], input[name="q"]')) {
      control.value = control.name === "sort" ? sort : (params.get(control.name) ?? "");
      if (control instanceof HTMLSelectElement && control.selectedIndex < 0)
        control.selectedIndex = 0;
    }
  });

  document.addEventListener("change", (event) => {
    const select = event.target;
    if (!(select instanceof HTMLSelectElement) || select.id !== "queue-default-order") return;
    if (select.form) select.form.requestSubmit();
  });

  // The header survives HTMX list swaps, so capture the current pushed URL
  // when the native preference form is submitted, not just on initial render.
  document.addEventListener("submit", (event) => {
    const form = event.target;
    if (!(form instanceof HTMLFormElement) || !form.classList.contains("queue-default-options"))
      return;
    const returnField = form.querySelector('input[name="return"]');
    if (returnField instanceof HTMLInputElement)
      returnField.value = window.location.pathname + window.location.search;
  });

  document.addEventListener("click", (event) => {
    if (event.defaultPrevented || event.button !== 0) return;
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    const target = event.target;
    if (!(target instanceof Element)) return;
    // A disclosure's summary keeps its toggle; rows folded inside a <details>
    // still navigate, and a click elsewhere in a disclosure finds no row.
    if (target.closest("a, button, input, select, textarea, label, summary")) return;
    const row = target.closest(
      "tr.queue-row[data-href], li.req[data-href], li.req-waiting[data-href]",
    );
    if (!row) return;
    const selection = window.getSelection();
    if (selection && selection.type === "Range" && String(selection).length > 0) return;
    const href = row.getAttribute("data-href");
    if (href) window.location.assign(href);
  });
})();
