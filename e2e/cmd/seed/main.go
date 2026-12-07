// Seed the tkt database: creates root user, category, and published workflow.
// Used by the E2E global setup to prepare the database before tests run.
//
// Usage:
//
//	go run ./e2e/cmd/seed/main.go --db=<path>
//	go run ./e2e/cmd/seed/main.go --db=<path> --pending-fixture="<name>:<email>:<google|microsoft>"
//	go run ./e2e/cmd/seed/main.go --db=<path> --desk-fixture
//
// The second form is the opt-in Pending-tab fixture (issue #419, S12): it seeds
// ONLY one account waiting for approval, with the provider identity a real
// company sign-in would have linked, and writes nothing else. The browser
// journeys that assert that tab ask for it by name against their own isolated
// database; the default run above is unchanged and never creates a waiting
// account.
//
// The third form is the opt-in desk fixture (issue #543): on a database the
// default run already seeded, it adds two agents of one desk, one agent of
// another, a requester, a claim workflow per desk and three tickets, two of
// them claimed through the real workflow path. The desk-visibility journeys ask
// for it; the default run never creates it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/heohlee/tkt/internal/adapters/sqlite"
	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

func main() {
	dbPath := flag.String("db", "", "path to the SQLite database")
	pendingFixture := flag.String("pending-fixture", "",
		`seed ONLY one account waiting for approval, as "<name>:<email>:<google|microsoft>" (opt-in Pending-tab fixture)`)
	deskFixture := flag.Bool("desk-fixture", false,
		"add the desk-visibility fixture (issue #543) to a database the default run already seeded")
	flag.Parse()
	if *dbPath == "" {
		fmt.Fprintln(os.Stderr, `usage: go run ./e2e/cmd/seed/main.go --db=<path> [--pending-fixture="<name>:<email>:<google|microsoft>" | --desk-fixture]`)
		os.Exit(1)
	}
	if err := checkFixtureFlags(*pendingFixture, *deskFixture); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	store, err := sqlite.Open(*dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer store.Close()

	if err := store.Migrate(context.Background()); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	// The opt-in fixture is its own run: it writes one waiting account and
	// returns before the base seed, so a database already seeded by the command
	// above gains exactly that row and the default path stays byte-identical.
	if *pendingFixture != "" {
		fixture, err := seedPendingFixture(context.Background(), store, *pendingFixture, time.Now().UTC())
		if err != nil {
			log.Fatalf("pending fixture: %v", err)
		}
		log.Printf("pending fixture: %s <%s> (id=%d, provider=%s)",
			fixture.User.Name, fixture.User.Email, fixture.User.ID, fixture.Identity.Provider)
		fmt.Println("pending fixture complete")
		return
	}
	if *deskFixture {
		if err := seedDeskFixture(context.Background(), store, fakeClock{}); err != nil {
			log.Fatalf("desk fixture: %v", err)
		}
		fmt.Println("desk fixture complete")
		return
	}

	clock := fakeClock{}

	userSvc := application.NewUserService(store.UserStore(), clock)
	catSvc := application.NewCategoryService(store.CategoryStore(), clock)
	deskSvc := application.NewDeskService(store.DeskStore(), store.UserStore(), clock)
	workflowSvc := application.NewWorkflowService(store.WorkflowStore())

	// Create root user
	root, err := userSvc.BootstrapRoot(context.Background(), application.CreateUserInput{
		Name:     "Alice Admin",
		Email:    "alice@example.com",
		Password: "SuperSecret42!",
	})
	if err != nil {
		log.Fatalf("create root user: %v", err)
	}
	log.Printf("root user: %s <%s> (id=%d)", root.Name, root.Email, root.ID)

	// Create category
	cat, err := catSvc.Create(context.Background(), "General")
	if err != nil {
		log.Fatalf("create category: %v", err)
	}
	log.Printf("category: %s (id=%d)", cat.Name, cat.ID)

	// Save the workflow: one assignee form step carrying its instructions.
	// Saving IS publishing (S3), so this creates version 1 that new tickets run
	// on; a step with no fields completes with no answers.
	workflow := domain.WorkflowDefinition{{
		Type: domain.StepForm,
		Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: "Handle the ticket"},
	}}
	_, issues, err := workflowSvc.SaveVersion(context.Background(), *root, cat.ID, workflow, domain.OnFinishLeaveOpen, 0)
	if err != nil {
		log.Fatalf("save workflow: %v", err)
	}
	if len(issues) > 0 {
		log.Fatalf("save issues: %v", issues)
	}
	log.Printf("saved workflow for category %d", cat.ID)

	// A second desk with its own category, so journeys can tell two desks apart.
	desk, err := deskSvc.Create(context.Background(), *root, "General Support")
	if err != nil {
		log.Fatalf("create desk: %v", err)
	}
	log.Printf("desk: %s (id=%d)", desk.Name, desk.ID)

	legacyCategory, err := catSvc.CreateWithDescription(context.Background(), "Legacy Support Category", "Category of the General Support desk")
	if err != nil {
		log.Fatalf("create legacy category: %v", err)
	}
	log.Printf("legacy category: %s (id=%d)", legacyCategory.Name, legacyCategory.ID)

	// A PUBLISHED category that cannot move a ticket (issue #239). The publish
	// gate refuses an assignment step on a desk with no eligible member, so the
	// desk is staffed first, the workflow published, and the member removed: the
	// only honest way to reach the state, and the one the requester's picker has
	// to state instead of handing over a dead end.
	unstaffedDesk, err := deskSvc.Create(context.Background(), *root, "Unstaffed Desk")
	if err != nil {
		log.Fatalf("create unstaffed desk: %v", err)
	}
	if err := deskSvc.AddMember(context.Background(), *root, unstaffedDesk.ID, root.ID); err != nil {
		log.Fatalf("staff unstaffed desk: %v", err)
	}
	unrunnableCategory, err := catSvc.CreateWithDescription(context.Background(), "Unrunnable Requests", "Published while staffed, then unstaffed")
	if err != nil {
		log.Fatalf("create unrunnable category: %v", err)
	}
	assignWorkflow := domain.WorkflowDefinition{{
		Type:         domain.StepAssignToDesk,
		AssignToDesk: &domain.AssignToDeskStep{DeskID: unstaffedDesk.ID, Strategy: domain.StrategyLeastLoaded},
	}}
	_, assignIssues, err := workflowSvc.SaveVersion(context.Background(), *root, unrunnableCategory.ID, assignWorkflow, domain.OnFinishResolve, 0)
	if err != nil {
		log.Fatalf("save unrunnable workflow: %v", err)
	}
	if len(assignIssues) > 0 {
		log.Fatalf("save unrunnable issues: %v", assignIssues)
	}
	if err := deskSvc.RemoveMember(context.Background(), *root, unstaffedDesk.ID, root.ID); err != nil {
		log.Fatalf("unstaff desk: %v", err)
	}
	log.Printf("unrunnable category: %s (id=%d, desk=%d)", unrunnableCategory.Name, unrunnableCategory.ID, unstaffedDesk.ID)

	fmt.Println("seed complete")
}

type fakeClock struct{}

func (fakeClock) Now() time.Time { return time.Now().UTC() }

// pendingFixtureMicrosoftTenant is the directory the fixture identity names for
// Microsoft, the same GUID the Go fixtures and the Settings tests use. Nothing
// talks to the provider: the row exists so the Pending tab has a truthful
// provider to state.
const pendingFixtureMicrosoftTenant = "0f8fad5b-d9cb-469f-a165-70867728950e"

// pendingFixture is one waiting account and the identity it was linked with.
type pendingFixture struct {
	User     *domain.User
	Identity *application.CompanyIdentity
}

// parsePendingFixture reads the closed three-part spec: a display name, an
// address, and one of the supported providers. Anything else is refused, so a
// typo fails the command instead of seeding a half-account.
func parsePendingFixture(spec string) (name, email string, provider application.CompanyProvider, err error) {
	parts := strings.Split(spec, ":")
	if len(parts) != 3 {
		return "", "", "", errors.New(`the fixture must read "<name>:<email>:<google|microsoft>"`)
	}
	name, email = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	provider, ok := application.ParseCompanyProvider(strings.TrimSpace(parts[2]))
	if name == "" || email == "" || !ok {
		return "", "", "", errors.New(`the fixture must read "<name>:<email>:<google|microsoft>"`)
	}
	if !strings.Contains(email, "@") {
		return "", "", "", errors.New("the fixture email needs an address, such as wanda@example.com")
	}
	return name, email, provider, nil
}

// pendingFixtureIdentity answers the issuer and subject the fixture stores for a
// provider. The issuer is the real issuer shape the flow verifies and the
// subject is derived from the fixture's own address, so two fixtures never share
// the identity pair the table makes unique.
func pendingFixtureIdentity(provider application.CompanyProvider, email string) (issuer, subject string) {
	switch provider {
	case application.ProviderGoogle:
		return "https://accounts.google.com", "fixture-google-" + strings.ToLower(email)
	default:
		return "https://login.microsoftonline.com/" + pendingFixtureMicrosoftTenant + "/v2.0", "fixture-microsoft-" + strings.ToLower(email)
	}
}

// seedPendingFixture stores ONE account that waits for approval together with the
// provider identity a real company sign-in would have linked (issue #419, S3).
// It goes through the same store port the sign-in flow uses, so the fixture is
// the row production creates: a requester with no password, inactive and
// pending, and exactly one identity. It never announces the account: the notices
// the flow writes belong to the flow, and a fixture must not mimic its side
// effects.
func seedPendingFixture(ctx context.Context, store *sqlite.Store, spec string, at time.Time) (pendingFixture, error) {
	name, email, provider, err := parsePendingFixture(spec)
	if err != nil {
		return pendingFixture{}, err
	}
	issuer, subject := pendingFixtureIdentity(provider, email)
	user := &domain.User{
		Name: name, Email: email, PasswordHash: "", Role: domain.RoleUser,
		Active: false, Pending: true, CreatedAt: at,
	}
	identity := &application.CompanyIdentity{
		Provider: provider, Issuer: issuer, Subject: subject, Email: email,
		CreatedAt: at, LastSignInAt: at,
	}
	if err := store.CompanyIdentityStore().CreateUserWithIdentity(ctx, user, identity, nil); err != nil {
		return pendingFixture{}, fmt.Errorf("create the waiting account %q: %w", email, err)
	}
	return pendingFixture{User: user, Identity: identity}, nil
}

// checkFixtureFlags refuses both opt-in fixtures in one run: each is its own run
// that returns before anything else, so a combined request would silently seed
// only the first.
func checkFixtureFlags(pendingFixture string, deskFixture bool) error {
	if pendingFixture != "" && deskFixture {
		return errors.New("--pending-fixture and --desk-fixture are separate runs: pass one of them per run")
	}
	return nil
}

// The desk fixture (issue #543): who and what the desk-visibility journeys read.
// Every agent's password meets the instance minimum of 12 characters.
const deskFixturePassword = "Secret123!42"

// deskFixtureAgent is one agent of the fixture and the desk they belong to.
type deskFixtureAgent struct {
	Name, Email, Desk string
}

var deskFixtureAgents = []deskFixtureAgent{
	{Name: "Bruno Desk", Email: "bruno-desk@example.com", Desk: "Front Desk"},
	{Name: "Eva Desk", Email: "eva-desk@example.com", Desk: "Front Desk"},
	{Name: "Hugo Networks", Email: "hugo-networks@example.com", Desk: "Networks"},
}

// seedDeskFixture adds the desk fixture through the real services: the people
// (each agent promoted the way an administrator would), the two desks and their
// members, one category per desk whose workflow asks the desk to claim the
// ticket and then waits on the assignee's "Handle the ticket" step, and three
// tickets of the requester. "Production server down" is claimed by Bruno and
// "Switch offline" by Hugo, through the same runner and unit of work the claim
// button uses; "Design licence request" waits for the Front Desk to claim it.
func seedDeskFixture(ctx context.Context, store *sqlite.Store, clock domain.Clock) error {
	root, err := store.UserStore().GetByEmail(ctx, "alice@example.com")
	if err != nil {
		return fmt.Errorf("the desk fixture needs the default seed first: %w", err)
	}
	userSvc := application.NewUserService(store.UserStore(), clock)
	deskSvc := application.NewDeskService(store.DeskStore(), store.UserStore(), clock)
	catSvc := application.NewCategoryService(store.CategoryStore(), clock)
	workflowSvc := application.NewWorkflowService(store.WorkflowStore())

	requester, err := userSvc.Create(ctx, *root, application.CreateUserInput{Name: "Dani Requester", Email: "dani-requester@example.com", Password: deskFixturePassword})
	if err != nil {
		return fmt.Errorf("create the requester: %w", err)
	}
	desks := map[string]int64{}
	agents := map[string]*domain.User{}
	for _, a := range deskFixtureAgents {
		u, err := userSvc.Create(ctx, *root, application.CreateUserInput{Name: a.Name, Email: a.Email, Password: deskFixturePassword})
		if err != nil {
			return fmt.Errorf("create %s: %w", a.Email, err)
		}
		u.Role = domain.RoleAgent
		if err := store.UserStore().Update(ctx, u); err != nil {
			return fmt.Errorf("promote %s: %w", a.Email, err)
		}
		agents[a.Email] = u
		if _, ok := desks[a.Desk]; !ok {
			desk, err := deskSvc.Create(ctx, *root, a.Desk)
			if err != nil {
				return fmt.Errorf("create desk %s: %w", a.Desk, err)
			}
			desks[a.Desk] = desk.ID
		}
		if err := deskSvc.AddMember(ctx, *root, desks[a.Desk], u.ID); err != nil {
			return fmt.Errorf("add %s to %s: %w", a.Email, a.Desk, err)
		}
	}
	categories := map[string]int64{}
	for _, desk := range []string{"Front Desk", "Networks"} {
		cat, err := catSvc.Create(ctx, desk+" Requests")
		if err != nil {
			return fmt.Errorf("create the %s category: %w", desk, err)
		}
		def := domain.WorkflowDefinition{
			{Type: domain.StepAssignToDesk, AssignToDesk: &domain.AssignToDeskStep{DeskID: desks[desk], Strategy: domain.StrategyClaim}},
			{Type: domain.StepForm, Form: &domain.FormStep{Actor: domain.FormActorAssignee, Instructions: "Handle the ticket"}},
		}
		_, issues, err := workflowSvc.SaveVersion(ctx, *root, cat.ID, def, domain.OnFinishLeaveOpen, 0)
		if err != nil {
			return fmt.Errorf("save the %s workflow: %w", desk, err)
		}
		if len(issues) > 0 {
			return fmt.Errorf("the %s workflow was refused: %v", desk, issues)
		}
		categories[desk] = cat.ID
	}

	views := application.NewViewBuilder(store.TicketStore(), store.UserStore(), store.CategoryStore(), store.CommentStore(), store.AuditStore(), store.DeskStore())
	runner := application.NewWorkflowRunner(clock)
	tickets := application.NewTicketServiceWithWorkflowCreate(store.TicketStore(), store.UserStore(), store.CategoryStore(), store.TicketUnitOfWork(),
		views, clock, store.WorkflowVersionStore(), runner, store.WorkflowUnitOfWork(), nil)
	for _, tk := range []struct {
		title, desk, claimant string
		priority              domain.Priority
	}{
		{"Production server down", "Front Desk", "bruno-desk@example.com", domain.PriorityCritical},
		{"Design licence request", "Front Desk", "", domain.PriorityMedium},
		{"Switch offline", "Networks", "hugo-networks@example.com", domain.PriorityHigh},
	} {
		created, err := tickets.Create(ctx, *requester, application.CreateTicketInput{Title: tk.title, Description: "Desk fixture ticket", CategoryID: categories[tk.desk], Priority: tk.priority})
		if err != nil {
			return fmt.Errorf("create %q: %w", tk.title, err)
		}
		if tk.claimant == "" {
			continue
		}
		claimant := agents[tk.claimant]
		snap, err := store.WorkflowRunStore().GetWorkflowExecution(ctx, created.ID)
		if err != nil || snap == nil {
			return fmt.Errorf("read the run of %q: %v", tk.title, err)
		}
		plan, err := runner.PlanComplete(ctx, *snap, application.CompleteWorkflowCommand{
			TicketID: created.ID, ActorUserID: claimant.ID, ActorName: claimant.Name, ActorRole: claimant.Role, ExpectedPosition: 1,
		})
		if err != nil {
			return fmt.Errorf("plan the claim of %q: %w", tk.title, err)
		}
		if _, err := store.WorkflowUnitOfWork().ApplyWorkflowPlan(ctx, plan); err != nil {
			return fmt.Errorf("claim %q: %w", tk.title, err)
		}
	}
	log.Printf("desk fixture: %d agents, desks %v, categories %v", len(agents), desks, categories)
	return nil
}
