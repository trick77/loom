package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/ideas"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/schedule"
	"github.com/trick77/loom/internal/strava"
	"github.com/trick77/loom/internal/webpush"
	"github.com/trick77/ship/kit/waittest"
)

const threadAttr = "thread_id=thr_1"

func existingThread() *fakeThreadStore {
	return &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
}

// An answer that cannot be stored ends its turn with an error, never with
// done: the client would show an answer the thread does not have.
func TestStreamReportsAnAnswerItCouldNotStore(t *testing.T) {
	store := existingThread()
	srv := newAuthenticatedServer(t, Deps{Thread: brokenStore{store, []string{"AddMessageWithCitations"}}, LLM: fakeChatClient{}})
	logs := recordLogs(t)

	body := waitRecorder(t, startStream(srv, `{"content":"Hi"}`)).Body.String()

	if !strings.Contains(body, `event: error`+"\n"+`data: {"error":"persist assistant message failed"}`) || strings.Contains(body, "event: assistant_message") {
		t.Fatalf("stream = %s", body)
	}
	logs.want(t, "persist assistant message failed", threadAttr, storageErr)
}

// A title is decoration: without it the turn still ends as answered.
func TestStreamEndsWithDoneWhenTheTitleFails(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle}}
	srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: fakeChatClient{TitleErr: errStorage}})
	logs := recordLogs(t)

	body := waitRecorder(t, startStream(srv, `{"content":"Hi"}`)).Body.String()

	if !strings.Contains(body, "event: assistant_message") || !strings.Contains(body, "event: done") {
		t.Fatalf("stream = %s", body)
	}
	logs.want(t, "thread title generation failed", threadAttr, storageErr)
}

// Queued messages the chain can neither answer nor hand back stay queued for
// the next boot, and the stream still ends.
func TestQueueSurvivesATurnThatCannotReadIt(t *testing.T) {
	for name, c := range map[string]struct {
		broken []string
		logs   []string
	}{
		"look":                  {[]string{"HasQueued"}, []string{"check queued messages failed"}},
		"pick up and hand back": {[]string{"ConsumeQueued", "DrainQueued"}, []string{"start follow-up turn failed", "return queued messages failed"}},
	} {
		t.Run(name, func(t *testing.T) {
			store := existingThread()
			client := newGatedChatClient()
			srv := newAuthenticatedServer(t, Deps{Thread: brokenStore{store, c.broken}, LLM: client})
			logs := recordLogs(t)
			done := startStream(srv, `{"content":"Hi","clientMessageId":"send-1"}`)
			waitEntered(t, client)
			if rec := queueRequest(t, srv, "Second", "send-2"); rec.Code != http.StatusAccepted {
				t.Fatalf("queue status = %d", rec.Code)
			}
			close(client.release)
			body := waitRecorder(t, done).Body.String()

			if strings.Count(body, "event: assistant_message") != 1 || !strings.HasSuffix(strings.TrimSpace(body), "event: done\ndata: {}") {
				t.Fatalf("stream = %s", body)
			}
			if queued := store.Queue.Snapshot(); len(queued) != 1 || queued[0].Content != "Second" {
				t.Fatalf("queue = %+v, want the message kept", queued)
			}
			for _, msg := range c.logs {
				logs.want(t, msg, threadAttr, storageErr)
			}
		})
	}
}

// A stop still stops when what is queued cannot be handed back.
func TestStopWorksWhenTheQueueCannotBeDrained(t *testing.T) {
	s := newServer(Deps{Thread: brokenStore{existingThread(), []string{"DrainQueued"}}})
	var cause error
	_, unregister := s.activeStreams.registerStream(testUser.ID, "thr_1", "send-1", func(err error) { cause = err }, nil)
	defer unregister()
	logs := recordLogs(t)
	req := authenticatedRequest(http.MethodPost, "/?sendId=send-1", "")
	req.SetPathValue("threadID", "thr_1")
	rec := httptest.NewRecorder()

	auth.NewMiddleware(fakeSessionStore{userID: testUser.ID}, fakeUserStore{user: testUser, ok: true}).
		RequireAuth(http.HandlerFunc(s.handleStopStreamMessage)).ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent || !errors.Is(cause, errStreamStopRequested) {
		t.Fatalf("stop = %d, cause %v", rec.Code, cause)
	}
	logs.want(t, "drain queued messages failed", threadAttr, storageErr)
}

// The message is queued before its model slot is saved; failing then would
// make the client send it twice.
func TestQueueAcceptsAMessageWhoseSlotIsNotSaved(t *testing.T) {
	store := existingThread()
	store.UpdateThreadErr = errStorage
	client := newGatedChatClient()
	srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: client, Model: deepModelInfo()})
	logs := recordLogs(t)
	done := startStream(srv, `{"content":"Hi","clientMessageId":"send-1"}`)
	waitEntered(t, client)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:queue", `{"content":"Second","clientMessageId":"send-2","chatSlot":"deep"}`))
	queued := store.Queue.Snapshot()
	close(client.release)
	waitRecorder(t, done)

	if rec.Code != http.StatusAccepted || len(queued) != 1 {
		t.Fatalf("queue = %d with %d messages, want 202 with one", rec.Code, len(queued))
	}
	logs.want(t, "save queued message chat slot failed", threadAttr, storageErr)
}

func TestResumeQueuedTurnsStartsNothingItCannotRead(t *testing.T) {
	for name, c := range map[string]struct {
		broken []string
		users  UserService
		log    string
		attrs  []string
	}{
		"threads": {[]string{"ThreadsWithQueued"}, fakeUserStore{user: testUser, ok: true}, "list queued threads failed", nil},
		"user":    {nil, brokenUsers{}, "user not found", []string{`area="resume queued turn"`, userAttr, threadAttr}},
	} {
		t.Run(name, func(t *testing.T) {
			store := existingThread()
			if _, err := store.EnqueueMessage(t.Context(), testUser.ID, "thr_1", "left over", nil, "send-7"); err != nil {
				t.Fatal(err)
			}
			s := newServer(Deps{Thread: brokenStore{store, c.broken}, LLM: fakeChatClient{}, Users: c.users})
			logs := recordLogs(t)

			s.resumeQueuedTurns(t.Context())
			drainBackground(t, s)

			logs.want(t, c.log, append(c.attrs, storageErr)...)
			if len(store.Queue.Snapshot()) != 1 || len(store.Messages) != 0 {
				t.Fatalf("queue %+v, messages %+v: want the message left for the next boot", store.Queue.Snapshot(), store.Messages)
			}
		})
	}
}

// A run thread is not renamed while its schedule's name cannot be read.
func TestRunThreadKeepsItsNameWithoutItsSchedule(t *testing.T) {
	f := newScheduleFixture(t)
	sch := newRunnerSchedule(t, f)
	c := &turnChain{s: newServer(f.deps), user: testUser, threadID: "thr_1"}
	thread := chat.Thread{ID: "thr_1", Title: sch.Name, ScheduleID: &sch.ID}
	if !c.needsTitle(t.Context(), thread, chat.Message{Content: "When?"}) {
		t.Fatal("a reply does not name the run thread even with its schedule there")
	}
	breakTable(t, f.db, "schedules")
	logs := recordLogs(t)
	if c.needsTitle(t.Context(), thread, chat.Message{Content: "When?"}) {
		t.Fatal("renamed without knowing the schedule's name")
	}
	logs.want(t, "schedule lookup for thread title failed", threadAttr, "err=")
}

func TestIncognitoStreamFailures(t *testing.T) {
	t.Run("panic", func(t *testing.T) {
		srv := newAuthenticatedServer(t, Deps{Thread: &fakeThreadStore{}, LLM: fakeChatClient{StreamPanic: true}})
		logs := recordLogs(t)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/incognito/messages:stream", `{"content":"Hi"}`))
		if !strings.Contains(rec.Body.String(), "event: error\ndata: {\"error\":\"internal server error\"}") {
			t.Fatalf("stream = %s", rec.Body)
		}
		logs.want(t, "panic recovered mid-stream", "panic=", "path=/api/incognito/messages:stream", "stack=")
	})
	t.Run("client gone", func(t *testing.T) {
		// Not a word yet: a partial answer would be kept.
		client := &blockingChatClient{started: make(chan struct{}), done: make(chan struct{})}
		srv := newAuthenticatedServer(t, Deps{Thread: &fakeThreadStore{}, LLM: client})
		logs := recordLogs(t)
		ctx, leave := context.WithCancel(t.Context())
		defer leave()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/incognito/messages:stream", `{"content":"Hi"}`).WithContext(ctx))
			done <- rec
		}()
		waittest.Done(t, "turn reaching the model", client.started)
		leave()
		if body := waitRecorder(t, done).Body.String(); strings.Contains(body, "event: error") {
			t.Fatalf("a client that left is told of an error: %s", body)
		}
		logs.want(t, "incognito stream canceled", "cancel_source=", "err=")
	})
}

// accidentOnTheWay polls once during the way, with an accident on it, and
// waits for the push.
func (f *commuteFixture) accidentOnTheWay(t *testing.T) {
	t.Helper()
	f.poll(t, 100, accident)
	drainBackground(t, f.s)
}

// The worker's reads and books fail one by one: nothing is pushed on a guess,
// and the next poll finds it running.
func TestCommuteWorkerFailures(t *testing.T) {
	for name, c := range map[string]struct {
		breakIt func(*testing.T, *commuteFixture)
		log     string
		attrs   []string
	}{
		"prune and speeds": {
			func(t *testing.T, f *commuteFixture) { breakTable(t, f.db, "traffic_speeds") },
			"prune commutes failed", nil,
		},
		"traffic": {func(_ *testing.T, f *commuteFixture) { f.down = true }, "read traffic failed", nil},
		"ways":    {func(t *testing.T, f *commuteFixture) { breakTable(t, f.db, "commutes") }, "list commutes failed", nil},
		"user": {
			func(_ *testing.T, f *commuteFixture) { f.s.users = brokenUsers{} },
			"user not found", []string{`area="commute push"`, userAttr},
		},
		"claim": {
			func(t *testing.T, f *commuteFixture) { refuseWrites(t, f.db, "INSERT ON commute_trips") },
			"claim commute push failed", []string{userAttr},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCommuteFixture(t)
			f.remember(t)
			c.breakIt(t, f)
			logs := recordLogs(t)

			f.accidentOnTheWay(t)

			logs.want(t, c.log, append(c.attrs, "err=")...)
			if notes := f.news(t); len(notes) != 0 {
				t.Fatalf("news = %+v", notes)
			}
		})
	}
	t.Run("nothing broken", func(t *testing.T) {
		f := newCommuteFixture(t)
		f.remember(t)
		f.accidentOnTheWay(t)
		if notes := f.news(t); len(notes) != 1 {
			t.Fatalf("news = %+v, want the accident: the cases above prove nothing", notes)
		}
	})
}

func TestEndedTripsLogNewsTheyCannotSettle(t *testing.T) {
	f := newCommuteFixture(t)
	breakTable(t, f.db, "notifications")
	logs := recordLogs(t)
	f.w.endTrips(t.Context(), []string{testUser.ID, f.otherUID})
	for _, id := range []string{testUser.ID, f.otherUID} {
		logs.want(t, "read commute news failed", "user_id="+id, "err=")
	}
}

func TestTodaysCommuteLineNeedsItsRecords(t *testing.T) {
	for table, msg := range map[string]string{
		"commute_trips": "read commute trip failed",
		"commutes":      "read commute failed",
	} {
		t.Run(table, func(t *testing.T) {
			f := newCommuteFixture(t)
			f.remember(t)
			f.accidentOnTheWay(t)
			if f.line(t) == nil {
				t.Fatal("no line for the accident")
			}
			breakTable(t, f.db, table)
			logs := recordLogs(t)
			if line := f.line(t); line != nil {
				t.Fatalf("line = %+v, though it may be clicked away", line)
			}
			logs.want(t, msg, userAttr, "err=")
		})
	}
}

func TestCommuteDerivationInTheBackgroundLogsItsFailure(t *testing.T) {
	f := newCommuteFixture(t)
	if _, err := f.chat.AddUserFact(t.Context(), testUser.ID, "", chat.FactCategoryPersonal, "Drives to work", true); err != nil {
		t.Fatal(err)
	}
	f.model.err = errStorage
	logs := recordLogs(t)
	f.s.spawnCommute(t.Context(), testUser)
	drainBackground(t, f.s)
	logs.want(t, "derive commute failed", userAttr, "err=")
	if c, _, err := f.deps.Commutes.Get(t.Context(), testUser.ID); err != nil || len(c.Legs) != 0 {
		t.Fatalf("commute = %+v, %v", c, err)
	}
}

type undraftingLLM struct{}

func (undraftingLLM) DraftIdea(context.Context, string, string, string, string) (llm.IdeaDraft, error) {
	return llm.IdeaDraft{}, errStorage
}

func TestIdeaFailures(t *testing.T) {
	setup := func(t *testing.T) (*scheduleFixture, ideas.Idea) {
		f := newScheduleFixture(t)
		f.deps.Ideas, f.deps.IdeaLLM = ideas.NewStore(f.db), undraftingLLM{}
		f.handler = newAuthenticatedServer(t, f.deps)
		idea, err := f.deps.Ideas.Create(t.Context(), testUser.ID, ideas.StateOpen, ideas.Input{Title: "Rye", Reason: "too mild"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return f, idea
	}
	// The form then opens with an empty title.
	t.Run("draft", func(t *testing.T) {
		f, _ := setup(t)
		logs := recordLogs(t)
		rec := f.do(t, http.MethodPost, "/api/ideas:draft", `{"reason":"too mild"}`)
		if out := decodeInto[draftIdeaResponse](t, rec); rec.Code != http.StatusOK || out.Title != "" {
			t.Fatalf("draft = %d %s", rec.Code, rec.Body)
		}
		logs.want(t, "draft idea failed", userAttr, storageErr)
	})
	// The idea is done all the same.
	t.Run("notices", func(t *testing.T) {
		f, idea := setup(t)
		breakTable(t, f.db, "notifications")
		logs := recordLogs(t)
		rec := f.do(t, http.MethodPatch, "/api/ideas/"+idea.ID, `{"done":true}`)
		if got := decodeInto[ideas.Idea](t, rec); rec.Code != http.StatusOK || got.State != ideas.StateDone {
			t.Fatalf("patch = %d %s", rec.Code, rec.Body)
		}
		logs.want(t, "mark idea notifications read failed", "idea_id="+idea.ID, "err=")
	})
	// The model reads a failure, never an empty list or a card.
	t.Run("tools", func(t *testing.T) {
		f, idea := setup(t)
		tools := ideaToolRunner{s: newServer(f.deps)}
		breakTable(t, f.db, "ideas")
		logs := recordLogs(t)
		if out := tools.Lookup(t.Context(), testUser, true, ""); out != "tool failed: the ideas could not be read." {
			t.Errorf("lookup = %q", out)
		}
		logs.want(t, "ideas lookup failed", userAttr, "err=")
		for msg, args := range map[string]map[string]any{
			"propose idea failed":    {"action": "save", "title": "Vibe Kanban", "reason": "lab week"},
			"propose on idea failed": {"action": "done", "id": idea.ID},
		} {
			if out, card := tools.Propose(t.Context(), testUser, "thr_1", args); out != ideaFailed || card != nil {
				t.Errorf("%v = %q, %+v", args, out, card)
			}
			logs.want(t, msg, userAttr, "err=")
		}
	})
}

// refusingPush is a push service that takes nothing.
type refusingPush struct{ *fakePush }

func (refusingPush) Send(context.Context, webpush.Subscription, webpush.Message) error {
	return errors.New("413 payload too large")
}

func TestPushFailures(t *testing.T) {
	const phone = "https://web.push.apple.com/phone"
	subscribed := func(t *testing.T, sender PushSender) *scheduleFixture {
		f := newPushFixture(t, &fakePush{})
		f.deps.Push = sender
		f.handler = newAuthenticatedServer(t, f.deps)
		if err := f.deps.PushStore.Save(t.Context(), testUser.ID, webpush.Subscription{Endpoint: phone, P256dh: "p", Auth: "a"}, "", "BPUBLIC"); err != nil {
			t.Fatal(err)
		}
		return f
	}
	test := func(t *testing.T, f *scheduleFixture) int {
		return f.do(t, http.MethodPost, "/api/push/test", `{"endpoint":"`+phone+`","title":"t","body":"b"}`).Code
	}
	notify := func(t *testing.T, f *scheduleFixture) {
		s := newServer(f.deps)
		s.pushNotification(t.Context(), testUser.ID, schedule.Notification{Kind: schedule.KindScheduleRun, Title: "Cinema scout"})
		drainBackground(t, s)
	}

	t.Run("refused", func(t *testing.T) {
		f := subscribed(t, refusingPush{&fakePush{}})
		logs := recordLogs(t)
		if code := test(t, f); code != http.StatusBadGateway {
			t.Errorf("test push = %d, want 502", code)
		}
		notify(t, f)
		for _, msg := range []string{"test push failed", "push notification failed"} {
			logs.want(t, msg, `err="413 payload too large"`)
		}
		if n := countRows(t, f.db, "push_subscriptions"); n != 1 {
			t.Error("a refused message dropped the device")
		}
	})
	t.Run("gone device not dropped", func(t *testing.T) {
		f := subscribed(t, &fakePush{gone: map[string]bool{phone: true}})
		refuseWrites(t, f.db, "DELETE ON push_subscriptions")
		logs := recordLogs(t)
		if code := test(t, f); code != http.StatusGone {
			t.Errorf("test push = %d, want 410", code)
		}
		logs.want(t, "drop gone push subscription failed", "err=")
	})
	t.Run("delivery not marked", func(t *testing.T) {
		f := subscribed(t, &fakePush{})
		refuseWrites(t, f.db, "UPDATE ON push_subscriptions")
		logs := recordLogs(t)
		if code := test(t, f); code != http.StatusNoContent {
			t.Errorf("test push = %d, want 204: it was delivered", code)
		}
		logs.want(t, "mark push sent failed", "err=")
	})
	t.Run("devices unreadable", func(t *testing.T) {
		push := &fakePush{}
		f := subscribed(t, push)
		breakTable(t, f.db, "push_subscriptions")
		logs := recordLogs(t)
		notify(t, f)
		if sent := push.sentTo(); len(sent) != 0 {
			t.Errorf("sent to %v", sent)
		}
		logs.want(t, "list push subscriptions failed", "err=")
	})
}

// A sidecar's failure reaches the page as an outcome it can word, and the
// log with its cause, unless it is the service's own refusal.
func TestStravaFailures(t *testing.T) {
	down := errors.New("dial tcp: refused")
	t.Run("connect", func(t *testing.T) {
		logs := recordLogs(t)
		rec := stravaRequest(t, stravaServer(testUser, &fakeStrava{err: down}, testUser.ID), http.MethodGet, "/api/me/strava/connect")
		if loc := rec.Header().Get("Location"); loc != "/?strava=unavailable" || cookieNamed(rec, stravaStateCookie) != nil {
			t.Errorf("connect = %s", loc)
		}
		logs.want(t, "strava authorize URL failed", `err="dial tcp: refused"`)
	})
	for name, c := range map[string]struct {
		err     error
		outcome string
		logged  bool
	}{
		"refused":   {&strava.Error{Code: strava.CodeRejected, Reason: "used code"}, strava.CodeRejected, false},
		"malformed": {&strava.Error{Code: strava.CodeMalformed, Reason: "odd code"}, strava.CodeRejected, true},
		"storage":   {&strava.Error{Code: strava.CodeStorage, Reason: "disk full"}, strava.CodeStorage, true},
		"down":      {down, "unavailable", true},
	} {
		t.Run("callback "+name, func(t *testing.T) {
			h := stravaServer(testUser, &fakeStrava{connectErr: c.err}, testUser.ID)
			state := cookieNamed(stravaRequest(t, h, http.MethodGet, "/api/me/strava/connect"), stravaStateCookie)
			logs := recordLogs(t)
			rec := stravaRequest(t, h, http.MethodGet, "/api/strava/callback?code=c1&state="+nonce(state), state)
			if loc := rec.Header().Get("Location"); loc != "/?strava="+c.outcome {
				t.Errorf("callback = %s, want %s", loc, c.outcome)
			}
			if logged := logs.has("strava connect failed", "level=ERROR", "err="); logged != c.logged {
				t.Errorf("logged = %v, want %v:\n%s", logged, c.logged, logs)
			}
		})
	}
	t.Run("status", func(t *testing.T) {
		h := stravaServer(testUser, &fakeStrava{err: &strava.Error{Name: "strava", Code: strava.CodeStorage, Reason: "disk full"}}, testUser.ID)
		logs := recordLogs(t)
		rec := stravaRequest(t, h, http.MethodGet, "/api/me/strava")
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusInternalServerError || body["code"] != strava.CodeStorage {
			t.Errorf("status = %d %s", rec.Code, rec.Body)
		}
		logs.want(t, "sidecar failed", `err="strava: storage: disk full"`)
	})
}

// One file that cannot go does not keep the others, and nothing outside the
// user's folder is touched.
func TestArtifactCleanupGoesOnPastAFailure(t *testing.T) {
	usersDir := t.TempDir()
	last := writeUserFile(t, usersDir, "files/outputs/last.txt")
	// A folder with something in it cannot be removed as a file.
	stuck := filepath.Dir(writeUserFile(t, usersDir, "files/outputs/stuck/kept.txt"))
	outside := filepath.Join(usersDir, "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := recordLogs(t)

	newServer(Deps{UsersDir: usersDir}).cleanupArtifactFiles(testUser.ID, []artifact.Artifact{
		{ID: "art_out", VolumeRelPath: "../outside.txt"},
		{ID: "art_stuck", VolumeRelPath: "files/outputs/stuck"},
		{ID: "art_last", VolumeRelPath: "files/outputs/last.txt"},
	}, nil)

	logs.want(t, "artifact cleanup skipped unsafe path", "artifact_id=art_out", "err=")
	logs.want(t, "artifact cleanup failed", "artifact_id=art_stuck", "err=")
	if !exists(t, outside) || !exists(t, stuck) || exists(t, last) {
		t.Fatalf("outside %v, stuck %v, last %v: want the first two kept, the last gone", exists(t, outside), exists(t, stuck), exists(t, last))
	}
}

type unrecordingArtifacts struct{ fakeArtifactStore }

func (unrecordingArtifacts) SetThumbnailRelPath(context.Context, string, string, string) error {
	return errStorage
}

// A thumbnail whose path cannot be recorded is still served.
func TestThumbnailIsServedWhenItsPathIsNotRecorded(t *testing.T) {
	s, found := thumbnailTestServer(t, nil)
	s.artifacts = unrecordingArtifacts{fakeArtifactStore{Artifacts: []artifact.Artifact{found}}}
	logs := recordLogs(t)
	path, _, err := s.resolveOrCreateThumbnail(t.Context(), testUser.ID, found)
	if err != nil || !exists(t, path) {
		t.Fatalf("thumbnail = %q, %v", path, err)
	}
	logs.want(t, "persist artifact thumbnail path failed", "artifact_id=art_1", storageErr)
}

// The threads that could be listed are stopped even when the others could not.
func TestProjectDeleteStopsTheThreadsItCanList(t *testing.T) {
	s := newServer(Deps{Thread: brokenStore{existingThread(), []string{"ListThreadIDs"}}})
	stopped := make(chan error, 1)
	var unregister func()
	unregister = s.activeStreams.register(testUser.ID, "thr_archived", "", func(err error) {
		stopped <- err
		go unregister()
	}, nil)
	logs := recordLogs(t)
	if ids := s.stopProjectThreadStreams(t.Context(), testUser.ID, "proj_1"); !slices.Equal(ids, []string{"thr_archived"}) {
		t.Fatalf("stopped %v", ids)
	}
	if err := waittest.Recv(t, "archived thread's stream stopping", stopped); !errors.Is(err, errStreamThreadDeleted) {
		t.Fatalf("cause = %v", err)
	}
	logs.want(t, "list project threads for stream stop failed", "project_id=proj_1", "archived=false", storageErr)
}

func TestTimezoneHoldsForTheRequestWhenItCannotBeKept(t *testing.T) {
	logs := recordLogs(t)
	if tz := (&server{users: brokenUsers{}}).rememberTimezone(t.Context(), testUser, zoneRequest("Europe/Zurich")); tz != "Europe/Zurich" {
		t.Fatalf("zone = %q", tz)
	}
	logs.want(t, "keep timezone failed", userAttr, storageErr)
}

func TestBulkDeleteCountsOnlyWhatItDeleted(t *testing.T) {
	store := existingThread()
	srv := newAuthenticatedServer(t, Deps{Thread: brokenStore{store, []string{"DeleteThread thr_1"}}})
	logs := recordLogs(t)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads:delete", `{"threadIds":["thr_1","thr_2"]}`))
	if out := decodeInto[bulkDeleteThreadsResponse](t, rec); rec.Code != http.StatusOK || out.Deleted != 1 || !slices.Equal(store.DeletedThreads, []string{"thr_2"}) {
		t.Fatalf("bulk delete = %d %s, deleted %v", rec.Code, rec.Body, store.DeletedThreads)
	}
	logs.want(t, "thread delete failed, skipped", `area="bulk delete"`, threadAttr, storageErr)
}
