# User guide

**English** | [Español](../docs-es/user-guide.md)

A ticket has two sides: the person who reports a problem and the team that works on it. What
each role may do is in [Administration](administration.md#roles).

## Reporting a problem

### Find your tickets

**Tickets** opens **My tickets**, grouped by what each request needs from you:

- **Needs your action**: tickets on hold waiting for your reply, and resolved tickets waiting
  for your confirmation.
- **Open**: requests still being worked on.
- **Closed**: folded at the end.

A dot next to a title means something changed since you last opened that ticket.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/my-tickets-dark.webp">
  <img src="images/my-tickets-light.webp" alt="tkt My tickets: requests grouped by what they need from you" width="1440">
</picture>

### Create a ticket

**New ticket** asks for a title and a description, plus:

- **Category**: where the request belongs. Depending on the instance, you pick it on the same
  page or after choosing from the catalog.
- **Priority**: low, medium, high, or critical. It drives queue order.
- **Attachments**: up to 5 files of 10 MB each. A file must really be the type its name claims;
  a text file renamed to `.png` is refused.

Browse folders or search the catalog by category name, description, or folder path.
The picker searches category names and folder paths. Catalog cards and suggestions show
folder paths, not a category-owned desk: workflow steps determine responsibility.
Without JavaScript, folder links, catalog search, and the native category selector still work.

Category suggestions, when the instance offers them, are a hint: up to three, never applied for
you, and the catalog stays available.

A category appears in the picker only after its workflow is saved, so an empty picker means no
category has a saved workflow yet. A saved workflow that cannot run yet shows its reason instead of
letting you pick the category.

### Reply, hold and confirm

- While the ticket is open, write in the composer and choose **Reply**. Your reply is public and
  the team is notified.
- If the team puts the ticket **On hold**, the ticket shows what they need from you right above
  the reply box. The **On hold** label next to the title jumps there. Your reply ends the hold.
- When the team marks the ticket **Resolved**, the ticket asks **Is your issue solved?**. Choose
  **Yes, close ticket**, or **No, I still need help** to send it back. Sending it back asks for
  an optional reason, which the assignee reads in the activity and in the notification. A
  rejected resolution reopens the ticket without its workflow: the team handles it by hand, so a
  workflow cannot close it behind your back.
- Resolved and closed tickets have no reply box.

Everyone, requesters and staff alike, reads the same state names: **New**, **In Progress**,
**Resolved**, **Closed**, and **Cancelled**, plus the **On hold** label while the ticket waits for
you. The same names appear in your list, on the ticket, in notifications and in emails.

## Working on tickets

### Your queue

**My work** lists what you can act on:

- **Assigned to me**
- **Available to claim**: tickets waiting on a desk you belong to, when the workflow uses
  **Claim**. Choose **Claim** on a ticket's row to take it.
- **Assigned to teammates**: the open tickets of your desks that someone else holds, with who
  holds each one and the step it is on. If you belong to several desks, it lists all of them.
- **Resolved and closed**: your own finished tickets. A teammate's finished ticket is not listed
  here, but you can still open it from its link.

Each section heading shows how many tickets it holds. The search box and the sort order apply to
every section.

Staff can choose **Default sorting** on Tickets to save their default order: newest, priority, or urgency. With scripting, the choice saves immediately; without it, choose **Save preferences**.
On the staff queue, **Order by** changes the order for the current URL without changing that
default. The requester's grouped list remains ordered as before.

A **Least loaded** workflow assigns the ticket to an available member of the desk, so it never
waits in the claimable list.

### Work a ticket

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/ticket-detail-dark.webp">
  <img src="images/ticket-detail-light.webp" alt="tkt ticket detail: description, activity, properties, and the current workflow step" width="1440">
</picture>

- **State** moves through **Start**, **Resolve**, **Cancel ticket**, and **Reopen**, offering
  only the actions legal for that ticket.
- **Reply** is public: the requester reads it and is notified. Check **Internal comment** to write an
  internal note instead: the reply box takes the internal-comment colour and its button reads
  **Add internal note**. An internal note is staff-only and never shown to the requester,
  including its attachments.
- **Attachments** follow the comment they belong to: a file on an internal note is staff-only,
  any other file is visible to whoever can view the ticket.
- **Properties** changes the priority and reassigns the ticket when you have permission.
  Choosing another person for an assigned ticket opens **Reassign ticket**, which asks for a
  reason; the activity shows it under the change. Assigning an unassigned ticket saves at once.
  An agent who hands their own ticket to a teammate of the same desk stays on it and keeps
  viewing it. An agent who hands it to someone and so loses access to it goes back to their
  ticket list.

### Your desk's tickets

As an agent, you can view every ticket of the desks you belong to, whoever holds it and in any
state: its description, its steps, its activity with internal notes, and its files. A ticket's
desk is the one its **Desk** property names: the desk its workflow sends it to, which it keeps
after it is reopened or cancelled. A ticket no workflow sent to a desk has no desk, and only its
assignee (besides administrators) can view it.

On a ticket a teammate holds, **Assignee** in **Properties** names them, and the header offers
**Reassign to me** and **Follow**. You can:

- reply and write internal notes, with attachments;
- follow the ticket, and be mentioned: the mention list offers only staff who can view the
  ticket, you included;
- take it over with **Reassign to me**, which opens **Reassign ticket** with you as the new
  assignee and asks for a reason.

Changing the ticket stays with whoever holds it: you cannot resolve it, put it on hold, resume
it, cancel it, reopen it, complete its steps, change its priority or title, or assign it to a
third person. Being in a desk does not send you its notifications: you hear about a teammate's
ticket only when you follow it or are mentioned in it.

An agent of another desk cannot view the ticket at all. Leaving a desk, or being deactivated,
removes that access at once.

On a ticket still waiting for its desk to claim it, any member of the desk can reply before
claiming it; **Claim** stays available.

### Hold, resolve and close

- **Put on hold**, next to **Resolve** in the header, parks a ticket that waits on the
  requester. They see the reason you write, the resolution clock pauses, and the first-response
  clock keeps running. **Resume** takes its place while the ticket waits and ends the hold, and so
  does a public reply from the requester.
- **Resolve** asks the requester to confirm, as described above.
- A ticket with a requester cannot be closed by hand from the resolved state: only the
  requester's confirmation or a workflow step that closes it ends the ticket.
- **Cancel ticket** ends a ticket nobody will work on. It asks for confirmation and a reason the
  requester will see; **Keep ticket** leaves it as it was. A cancelled ticket is not open work: it
  leaves the **Unassigned** tab and the pending figures of **Metrics**, and both SLA clocks stop
  at the cancellation. A milestone still within its target reads **Stopped** and is never
  reported as breached; one already met stays **Met**, and one whose deadline had already
  passed stays **Breached**, in the ticket, the queue and **Metrics**: cancelling never erases a
  missed commitment.
- **Reopen**, from **Resolved**, **Closed** or **Cancelled**, requires a reason, which the
  activity shows, and returns the ticket to **In Progress**. Every reopen, and every rejected
  resolution, ends the ticket's workflow: the people involved handle it by hand with **Resolve**,
  **Put on hold** and replies, and resolving it asks the requester to confirm as usual. The
  ticket keeps its desk, and its resolution clock counts again toward the commitment made when it
  was created.

### Workflow steps

The ticket follows the workflow its category had when it was created, so editing a workflow
never changes a ticket already in flight. The **Steps** card in the ticket's activity lists
every step, how many are done and the one waiting now. The steps are described in
[Administration](administration.md#workflows).

**Send to a desk** gives the ticket to a desk. With **Claim**, any member of the desk takes it
from **Available to claim**; with **Least loaded**, tkt assigns it to the member with the fewest
open tickets.

**Ask a person** waits for the requester or the assignee. Whoever it waits for sees the
**Your turn** badge, or **Your desk** for a claim, and completes the step on that card:

- The step's instructions appear above the fields it asks for, and the **Steps** card names the
  step after them, so the person who has to act reads what is wanted before answering.
- The fields the step asks for appear there: short text, long text, a checkbox, or one choice
  from a list. A required field cannot be left empty. Fill them and choose **Complete**.
- A step with instructions and no fields is a task: read what to do, do it, and choose
  **Complete**.
- When the step is the last one and the workflow ends by resolving the ticket, the button reads
  **Complete and resolve** and asks for an optional **Closing note**. The note is a public reply,
  shown in the activity as the resolution, for the requester to read before confirming.
- The answers stay on the ticket, under the step that asked them.
- When the next step sends the ticket to a desk you are not on, you can no longer view it:
  completing takes you back to your ticket list.

Everyone else sees who the step waits for: **Waiting on <name>**, **Waiting on the requester**,
and **Waiting on you** for the person who can act. A step that needs an agent on a ticket nobody
holds says so instead of leaving the ticket stuck silently. While the ticket is **On hold**, the
card reads **Waiting for the requester** for all staff; the assignee can still complete the step.

When the last step is done, the workflow ends as its category was set to: the ticket stays open,
is marked **Resolved**, or is **Closed**. The **Steps** card stays on the ticket as a short
read-only record of the run — what each step was, who completed it and when — with no controls;
the answers themselves stay in the activity. The **Desk** property keeps the desk that last handled
the ticket.

A workflow that does not reach its end says why on the same card, with the steps that ran ticked
and no progress bar: **Workflow ended · ticket cancelled** for a cancelled ticket, and **Workflow
ended · handled manually** once the ticket was reopened or its resolution rejected.

Every entry in the activity names who did it. What a workflow does on its own, such as moving
the ticket to **in progress** after a claim or to **resolved** when the last step completes, is
signed **System**.

While a ticket is open, a change someone else makes that you can see (a comment, a state or hold
change, an assignment, a step) shows **New activity · Refresh** right under the ticket's title,
within the bell's next check. The page never reloads by itself; **Refresh** brings the ticket up
to date, takes you to the newest entry in the activity, and keeps the reply you are writing, its
**Internal comment** box and the files you chose.

## Notifications and preferences

The bell collects what happened on tickets you can see: assignments, new comments, state
changes, SLA warnings, holds, and resolution answers.

**Preferences** holds your ticket list order, the light, dark, or system theme, whether you also
get notifications by email (on by default, useful only when the instance has email), and your
own password when the instance allows it.

Changing your password signs out every other session; the one you change it from stays open.

## If you forget your password

With email configured and the feature enabled, the sign-in page carries **Forgot your
password?**. Enter your address and tkt sends a single-use link that expires after one hour. The
answer is the same whether or not the address has an account.

The link lets you choose a new password, signs the account out everywhere, and asks you to sign
in again. If two requests are sent for the same account at almost the same moment, both messages
may arrive and only the latest link works; the details are in
[Administration → Security](administration.md#security).

> [!NOTE]
> If no message arrives, the instance either does not offer recovery or has no working mail
> server.
