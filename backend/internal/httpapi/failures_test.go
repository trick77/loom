package httpapi

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/ideas"
	"github.com/trick77/loom/internal/weather"
)

// brokenStore is a thread store whose methods named in broken fail.
type brokenStore struct {
	*fakeThreadStore
	broken []string
}

func (s brokenStore) err(method string) error {
	if slices.Contains(s.broken, method) {
		return errStorage
	}
	return nil
}

func (s brokenStore) GetProject(ctx context.Context, userID, id string) (chat.Project, bool, error) {
	if err := s.err("GetProject"); err != nil {
		return chat.Project{}, false, err
	}
	return s.fakeThreadStore.GetProject(ctx, userID, id)
}

func (s brokenStore) ListProjects(ctx context.Context, userID string, archived bool) ([]chat.Project, error) {
	if err := s.err("ListProjects"); err != nil {
		return nil, err
	}
	return s.fakeThreadStore.ListProjects(ctx, userID, archived)
}

func (s brokenStore) GetProjectMemory(ctx context.Context, userID, id string) (chat.ProjectMemory, bool, error) {
	if err := s.err("GetProjectMemory"); err != nil {
		return chat.ProjectMemory{}, false, err
	}
	return s.fakeThreadStore.GetProjectMemory(ctx, userID, id)
}

func (s brokenStore) SetAutoProjectDescription(ctx context.Context, userID, id, description string, threads int) (chat.Project, bool, error) {
	if err := s.err("SetAutoProjectDescription"); err != nil {
		return chat.Project{}, false, err
	}
	return s.fakeThreadStore.SetAutoProjectDescription(ctx, userID, id, description, threads)
}

func (s brokenStore) CountOtherThreads(_ context.Context, _, _ string, _ chat.ListThreadsOptions) (int, error) {
	if err := s.err("CountOtherThreads"); err != nil {
		return 0, err
	}
	return 2, nil
}

func (s brokenStore) ListThreadIDs(_ context.Context, _ string, opts chat.ListThreadsOptions) ([]string, error) {
	if err := s.err("ListThreadIDs"); err != nil && !opts.Archived {
		return nil, err
	}
	return []string{"thr_archived"}, nil
}

func (s brokenStore) ListUserDirectives(ctx context.Context, userID string) ([]chat.UserDirective, error) {
	if err := s.err("ListUserDirectives"); err != nil {
		return nil, err
	}
	return s.fakeThreadStore.ListUserDirectives(ctx, userID)
}

func (s brokenStore) ListActiveUserFacts(ctx context.Context, userID string) ([]chat.UserFact, error) {
	if err := s.err("ListActiveUserFacts"); err != nil {
		return nil, err
	}
	return s.fakeThreadStore.ListActiveUserFacts(ctx, userID)
}

func (s brokenStore) HasQueued(ctx context.Context, userID, threadID string) (bool, error) {
	if err := s.err("HasQueued"); err != nil {
		return false, err
	}
	return s.fakeThreadStore.HasQueued(ctx, userID, threadID)
}

func (s brokenStore) DrainQueued(ctx context.Context, userID, threadID string) ([]chat.QueuedMessage, error) {
	if err := s.err("DrainQueued"); err != nil {
		return nil, err
	}
	return s.fakeThreadStore.DrainQueued(ctx, userID, threadID)
}

func (s brokenStore) ConsumeQueued(ctx context.Context, userID, threadID string) ([]chat.Message, error) {
	if err := s.err("ConsumeQueued"); err != nil {
		return nil, err
	}
	return s.fakeThreadStore.ConsumeQueued(ctx, userID, threadID)
}

func (s brokenStore) ThreadsWithQueued(ctx context.Context) ([]chat.QueuedThread, error) {
	if err := s.err("ThreadsWithQueued"); err != nil {
		return nil, err
	}
	return s.fakeThreadStore.ThreadsWithQueued(ctx)
}

func (s brokenStore) AddMessageWithCitations(ctx context.Context, userID, threadID string, role chat.Role, content string, usage chat.MessageTokenUsage, artifacts, trace, citations, blocks json.RawMessage, readOutside bool) (chat.Message, error) {
	if err := s.err("AddMessageWithCitations"); err != nil {
		return chat.Message{}, err
	}
	return s.fakeThreadStore.AddMessageWithCitations(ctx, userID, threadID, role, content, usage, artifacts, trace, citations, blocks, readOutside)
}

func (s brokenStore) DeleteThread(ctx context.Context, userID, threadID string) (bool, error) {
	if slices.Contains(s.broken, "DeleteThread "+threadID) {
		return false, errStorage
	}
	return s.fakeThreadStore.DeleteThread(ctx, userID, threadID)
}

// brokenUsers cannot be listed, found or written.
type brokenUsers struct{ fakeUserStore }

func (brokenUsers) ListUsers(context.Context) ([]auth.User, error) { return nil, errStorage }

func (brokenUsers) FindByID(context.Context, string) (auth.User, bool, error) {
	return auth.User{}, false, errStorage
}

func (brokenUsers) SetTimezone(context.Context, string, string) error { return errStorage }

// undescribingClient fails the project description.
type undescribingClient struct{ fakeChatClient }

func (undescribingClient) GenerateProjectDescription(context.Context, string, []string, string) (string, error) {
	return "", errStorage
}

const userAttr = "user_id=user_1"

// One scope of the sweep that fails does not keep it from the others.
func TestMemorySweepGoesOnPastAFailure(t *testing.T) {
	const area = `area="memory sweep"`
	project := func() *fakeThreadStore {
		stale := time.Now().Add(-2 * time.Hour)
		store := projectStore(chat.ProjectMemory{Content: "old", UpdatedAt: &stale}, 50,
			chat.Message{ID: "m1", ThreadID: "thr_1", Role: chat.RoleUser, Content: "I moved", CreatedAt: time.Now().Add(-time.Hour)})
		store.ProjectThreadTitles = []string{"Hotels"}
		return store
	}
	client := fakeChatClient{ProjectMemory: "new", ProjectDescription: "A trip."}
	sweep := func(store ThreadStore, users UserService, llm ChatClient) {
		(&MemoryWorker{s: &server{thread: store, users: users, llm: llm}}).runOnce(t.Context())
	}

	t.Run("facts", func(t *testing.T) {
		store, logs := project(), recordLogs(t)
		failing := client
		failing.FactErr = errStorage
		sweep(store, fakeUserStore{user: testUser, ok: true}, failing)
		logs.want(t, "user facts refresh failed", area, userAttr, storageErr)
		if store.ProjectMemory.Content != "new" || store.Project.Description != "A trip." {
			t.Fatalf("project = %q, %q: not refreshed after the facts failed", store.ProjectMemory.Content, store.Project.Description)
		}
	})
	t.Run("project memory", func(t *testing.T) {
		store, logs := project(), recordLogs(t)
		sweep(brokenStore{store, []string{"GetProjectMemory"}}, fakeUserStore{user: testUser, ok: true}, client)
		logs.want(t, "project memory refresh failed", area, "project_id=proj_1", storageErr)
		if store.Project.Description != "A trip." {
			t.Fatal("the description was not refreshed after the memory failed")
		}
	})
	t.Run("project description", func(t *testing.T) {
		store, logs := project(), recordLogs(t)
		sweep(brokenStore{store, []string{"GetProject"}}, fakeUserStore{user: testUser, ok: true}, client)
		logs.want(t, "project description refresh failed", area, "project_id=proj_1", storageErr)
		if store.ProjectMemory.Content != "new" {
			t.Fatalf("project memory = %q, want refreshed", store.ProjectMemory.Content)
		}
	})
	t.Run("projects", func(t *testing.T) {
		store, logs := project(), recordLogs(t)
		sweep(brokenStore{store, []string{"ListProjects"}}, fakeUserStore{user: testUser, ok: true}, client)
		logs.want(t, "list projects failed", area, userAttr, storageErr)
		if len(store.FactBatches) == 0 {
			t.Fatal("the facts were not refreshed")
		}
	})
	t.Run("users", func(t *testing.T) {
		store, logs := project(), recordLogs(t)
		sweep(store, brokenUsers{}, client)
		logs.want(t, "list users failed", area, storageErr)
		if len(store.FactBatches) != 0 || store.ProjectMemory.Content != "old" {
			t.Fatal("swept without users")
		}
	})
}

// The place and the way to work are read from the same facts, each on its own.
func TestMemorySweepLogsPlaceAndCommute(t *testing.T) {
	f := newCommuteFixture(t)
	loc := newLocationFixture(t)
	f.deps.Locations, f.deps.LocationLLM = loc.places, loc.llm
	s := newServer(f.deps)
	if _, err := f.chat.AddUserFact(t.Context(), testUser.ID, "", chat.FactCategoryPersonal, "Lives Zürich", true); err != nil {
		t.Fatal(err)
	}
	f.model.err = errStorage
	if err := loc.db.Close(); err != nil {
		t.Fatal(err)
	}
	logs := recordLogs(t)

	(&MemoryWorker{s: s}).runOnce(t.Context())

	logs.want(t, "deriving the user's location failed", `area="memory sweep"`, userAttr, "err=")
	logs.want(t, "deriving the user's commute failed", `area="memory sweep"`, userAttr, "err=")
}

func TestProjectDescriptionStaysWhenItsRefreshFails(t *testing.T) {
	for name, c := range map[string]struct {
		broken []string
		llm    ChatClient
		log    string
	}{
		"model": {nil, undescribingClient{}, "generate project description failed"},
		"write": {[]string{"SetAutoProjectDescription"}, fakeChatClient{ProjectDescription: "A trip."}, "persist project description failed"},
		"read":  {[]string{"GetProject"}, fakeChatClient{ProjectDescription: "A trip."}, "background project description refresh failed"},
	} {
		t.Run(name, func(t *testing.T) {
			store := projectStore(chat.ProjectMemory{}, 0)
			store.ProjectThreadTitles = []string{"Hotels"}
			s := newServer(Deps{Thread: brokenStore{store, c.broken}, LLM: c.llm})
			logs := recordLogs(t)

			s.maybeRefreshProjectDescriptionAsync(t.Context(), testUser, "proj_1")
			drainBackground(t, s)

			logs.want(t, c.log, "project_id=proj_1", storageErr)
			if store.ProjectDescriptionChanged || store.Project.Description != "" {
				t.Fatalf("description = %q", store.Project.Description)
			}
		})
	}
}

func TestProjectMemoryRefreshInTheBackgroundLogsItsFailure(t *testing.T) {
	store := projectStore(chat.ProjectMemory{Content: "old"}, 50, chat.Message{Role: chat.RoleUser, Content: "hi"})
	s := newServer(Deps{Thread: brokenStore{store, []string{"GetProjectMemory"}}, LLM: fakeChatClient{ProjectMemory: "new"}})
	logs := recordLogs(t)

	s.maybeRefreshProjectMemoryAsync(t.Context(), testUser, chat.Thread{ID: "thr_1", ProjectID: strPtr("proj_1")})
	drainBackground(t, s)

	logs.want(t, "background project memory refresh failed", "project_id=proj_1", storageErr)
	if store.ProjectMemory.Content != "old" {
		t.Fatalf("memory = %q, want untouched", store.ProjectMemory.Content)
	}
}

// A chat goes on with what could be read of its project and its user.
func TestChatContextLeavesOutWhatCannotBeRead(t *testing.T) {
	const memory, threads = "Travel month: May", "contains 2 other thread(s)"
	const directive, fact = "Always answer in rhyme", "Lives in Olten"
	for method, c := range map[string]struct {
		log           string
		want, without []string
	}{
		"GetProject":          {"load project for context failed", []string{directive, fact}, []string{"Amsterdam Trip", memory, threads}},
		"GetProjectMemory":    {"load project memory failed", []string{"Amsterdam Trip", threads}, []string{memory}},
		"CountOtherThreads":   {"count project threads failed", []string{"Amsterdam Trip", memory}, []string{"other thread(s)"}},
		"ListUserDirectives":  {"load user directives failed", []string{fact, memory}, []string{directive}},
		"ListActiveUserFacts": {"load user facts failed", []string{directive, memory}, []string{fact}},
	} {
		t.Run(method, func(t *testing.T) {
			store := projectStore(chat.ProjectMemory{Content: memory}, 0)
			store.UserDirectives = []chat.UserDirective{{ID: "d1", Content: directive}}
			store.Facts = []chat.UserFact{{ID: "f1", Category: chat.FactCategoryPersonal, Content: fact, Durable: true}}
			s := &server{thread: brokenStore{store, []string{method}}}
			logs := recordLogs(t)

			got := s.projectContextForThread(t.Context(), testUser.ID, chat.Thread{ID: "thr_1", ProjectID: strPtr("proj_1")}) +
				s.userContextForUser(t.Context(), testUser.ID)

			logs.want(t, c.log, storageErr)
			for _, part := range c.want {
				if !strings.Contains(got, part) {
					t.Errorf("context lacks %q:\n%s", part, got)
				}
			}
			for _, part := range c.without {
				if strings.Contains(got, part) {
					t.Errorf("context has %q:\n%s", part, got)
				}
			}
		})
	}
}

// New facts are still read when the standing instructions, only there to keep
// them apart, are not.
func TestFactRefreshGoesOnWithoutDirectives(t *testing.T) {
	store := &fakeThreadStore{Messages: []chat.Message{
		{ID: "m1", ThreadID: "thr_1", Role: chat.RoleUser, Content: "I moved to Zurich", CreatedAt: time.Now().Add(-time.Hour)},
	}}
	s := &server{thread: brokenStore{store, []string{"ListUserDirectives"}}, llm: fakeChatClient{FactOps: addOp("personal", "Lives Zurich")}}
	logs := recordLogs(t)

	if err := s.refreshUserFactsIfDue(t.Context(), testUser, 0); err != nil {
		t.Fatal(err)
	}
	logs.want(t, "load directives for user facts failed", storageErr)
	if len(store.Facts) != 1 || store.Facts[0].Content != "Lives Zurich" {
		t.Fatalf("facts = %+v", store.Facts)
	}
}

// A located town that cannot be read leaves the place the memory names.
func TestUnreadableLocatedPlaceFallsBackToTheMemory(t *testing.T) {
	f := newLocationFixture(t)
	f.addFact(t, "Lives Zürich")
	if err := f.s.resolveLocation(t.Context(), testUser); err != nil {
		t.Fatal(err)
	}
	breakTable(t, f.db, "user_located_places")
	logs := recordLogs(t)

	place, err := f.s.userPlace(t.Context(), testUser)
	if err != nil || place == nil || place.Name != "Zürich" {
		t.Fatalf("place = %+v, %v, want the memory's", place, err)
	}
	logs.want(t, "read located place failed, using the memory's", userAttr, "err=")
	if got := f.s.userContextForUser(t.Context(), testUser.ID); !strings.Contains(got, "Lives Zürich") || strings.Contains(got, "current location") {
		t.Fatalf("context = %q, want the facts alone", got)
	}
	logs.want(t, "load located place failed", "err=")
}

// The start page answers with what it could read.
func TestTodayLeavesOutWhatFails(t *testing.T) {
	t.Run("stores", func(t *testing.T) {
		f := newTodayFixture(t, true)
		f.deps.Ideas = ideas.NewStore(f.db)
		s := newServer(f.deps)
		f.handler = todayHandler(s, morning)
		for _, table := range []string{"notifications", "ideas", "user_locations", "user_location_state"} {
			breakTable(t, f.db, table)
		}
		logs := recordLogs(t)
		out := f.get(t)
		drainBackground(t, s)
		if len(out.Runs) != 0 || len(out.Ideas) != 0 || out.Location != nil || out.AskLocation || out.Date != "2026-11-09" {
			t.Fatalf("today = %+v, want the bare day and no question for the place", out)
		}
		for _, msg := range []string{"list unread runs failed", "list idea follow-ups failed", "read location failed", "derive location failed"} {
			logs.want(t, msg, userAttr, "err=")
		}
	})
	t.Run("forecast", func(t *testing.T) {
		f := newTodayFixture(t, true)
		mcp := f.deps.MCP.(fakeMCPService)
		mcp.CallFunc = func(_ context.Context, name string, _ map[string]any) (string, error) {
			if name == weather.ForecastTool {
				return "", errStorage
			}
			return todayAirJSON, nil
		}
		f.deps.MCP = mcp
		f.handler = todayHandler(newServer(f.deps), morning)
		logs := recordLogs(t)
		out := f.get(t)
		if out.Weather != nil || out.Air != nil || out.Location == nil || out.Sun == nil {
			t.Fatalf("today = %+v, want the place and its sun without weather", out)
		}
		logs.want(t, "forecast failed", "err=", "days=0")
	})
}
