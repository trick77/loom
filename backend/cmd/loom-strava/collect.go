package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/trick77/ship/kit/logging"
)

// The collector reads every new activity in full (detail, streams, Strava's
// zones) unasked, so a question about it, or a later evaluation over many,
// finds it in the store. What is missing is read off the store on every
// round, never remembered: a restart or an outage loses nothing.
const (
	// collectEvery is a little over settleTime: an activity one round brings
	// is settled by the next.
	collectEvery = 65 * time.Minute
	// collectWindow is how far back an activity counts as new: headWindow,
	// what a list read can still bring late.
	collectWindow = headWindow
	// collectPage is one look at the newest activities: one read a round and
	// user, where a head read takes two or more.
	collectPage = 30
	// collectSyncPages bounds the first list read of a user without one.
	collectSyncPages = 2
	// collect15Budget and collectDayBudget are the background's share of the
	// app's reads. The 15-minute one is well under coldBudget: at the same
	// mark a round with a backlog would stop the user's own cold reads.
	collect15Budget  = 0.25
	collectDayBudget = 0.5
	// collectRetry is how long an activity whose read failed (a timeout, an
	// answer that does not decode, Strava down) is passed over: more than one
	// round, so it cannot hold up the ones after it, and well under a day.
	collectRetry = 3 * time.Hour
)

// runCollector collects now and every collectEvery until ctx ends.
func (s *service) runCollector(ctx context.Context) {
	if len(s.collectFor) == 0 {
		slog.WarnContext(ctx, "STRAVA_USERS is empty: new activities are not read in the background")
		return
	}
	tick := time.NewTicker(collectEvery)
	defer tick.Stop()
	for {
		s.collectAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *service) collectAll(ctx context.Context) {
	s.mu.Lock()
	users := make([]string, 0, len(s.st.Users))
	for u, c := range s.st.Users {
		// A user taken off the list keeps the connection here, but loom offers
		// them neither tools nor the disconnect: nothing is read for them.
		// Without a known athlete nothing says whose data this is; the first
		// tool call learns it.
		if slices.Contains(s.collectFor, u) && !c.Expired && c.AthleteID != 0 {
			users = append(users, u)
		}
	}
	s.mu.Unlock()
	for _, u := range users {
		if !s.mayCollect(ctx) {
			return
		}
		if err := s.collect(ctx, u); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "collecting new activities stopped", logging.Err(err))
		}
	}
}

// mayCollect says whether the background may still read.
func (s *service) mayCollect(ctx context.Context) bool {
	now := s.now()
	return ctx.Err() == nil && s.rate.fraction15(now) < collect15Budget && s.rate.fractionDay(now) < collectDayBudget
}

// collect looks for user's new activities and reads what the store lacks of
// those in collectWindow, newest first.
func (s *service) collect(ctx context.Context, user string) error {
	defer s.flushIndex(user)
	if err := s.lookForNew(ctx, user); err != nil {
		return err
	}
	sl := s.slot(user)
	sl.dataMu.Lock()
	list := s.indexLocked(user, sl).between(s.now().Add(-collectWindow).Unix(), 0)
	sl.dataMu.Unlock()
	for _, x := range list {
		if err := s.collectActivity(ctx, user, x); err != nil {
			if errors.Is(err, errCollectStop) {
				return nil
			}
			return err
		}
	}
	return nil
}

// lookForNew brings the newest activities into the index: one page when it
// reaches back over the window and to what the index already holds, else the
// list sync. A page that does not must not go in: it would move the newest
// activity, from which the next head read counts its start, past a stretch
// nobody read.
func (s *service) lookForNew(ctx context.Context, user string) error {
	start := s.now().Add(-collectWindow)
	joined, err := s.peekNew(ctx, user, start)
	if err != nil || joined {
		return err
	}
	return s.syncIndex(ctx, user, start.Unix(), collectSyncPages)
}

// peekNew merges one page of the newest activities if it leaves no gap;
// false: not merged. It notes new ones as seen (settled) but says nothing
// about deleted ones, that stays with the head read.
func (s *service) peekNew(ctx context.Context, user string, start time.Time) (bool, error) {
	sl := s.slot(user)
	select {
	case sl.syncCh <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	defer func() { <-sl.syncCh }()
	athlete := s.athleteOf(user)
	sl.dataMu.Lock()
	x := s.indexLocked(user, sl)
	never, newest := x.Synced.IsZero(), x.newest()
	sl.dataMu.Unlock()
	if never || newest.IsZero() {
		return false, nil
	}
	if newest.Before(start) {
		start = newest
	}
	var got []summaryActivity
	q := url.Values{"per_page": {strconv.Itoa(collectPage)}, "page": {"1"}}
	if err := s.get(ctx, user, "/athlete/activities", q, &got); err != nil {
		return false, err
	}
	if !slices.ContainsFunc(got, func(a summaryActivity) bool { return !a.utcStart().After(start) }) {
		return false, nil
	}
	s.mergeHead(user, athlete, x, got, false, 0)
	return true, nil
}

// collectActivity reads what the store lacks of x once it is settled: not
// before, or a ride cropped right after its upload would keep the streams
// from before the crop next to the detail from after it.
func (s *service) collectActivity(ctx context.Context, user string, x summaryActivity) error {
	if !s.settled(user, x) {
		return nil
	}
	uc := s.cache(user)
	had := s.onDisk(user, x.ID, kindDetail)
	if !had || s.firstDayDetail(user, x) {
		err := s.collectRead(ctx, user, x.ID, kindDetail, func(ctx context.Context) error {
			// Past the memory: a copy there was read before it settled.
			_, err := s.activity(ctx, user, x.ID, true)
			if err == nil && had && s.firstDayDetail(user, x) {
				return errors.New("the second detail read was not stored")
			}
			return err
		})
		if err != nil {
			return err
		}
		if !s.onDisk(user, x.ID, kindDetail) {
			return nil // gone from Strava, or refused: the rest is too
		}
		if !had && s.earlyStreams(user, x) {
			s.forget(user, x.ID)
		}
	}
	if !x.Manual && !s.streamsKept(user, x.ID) {
		err := s.collectRead(ctx, user, x.ID, kindStreams, func(ctx context.Context) error {
			sr, err := s.streams(ctx, user, x.ID, false)
			if err == nil && sr.n == 0 {
				return errNothingToKeep
			}
			return err
		})
		if err != nil {
			return err
		}
		// Parsed streams are ~1 MB each: nobody asked for these yet.
		if s.onDisk(user, x.ID, kindStreams) {
			uc.streams.remove(kindStreams + "/" + strconv.FormatInt(x.ID, 10))
		}
	}
	if (x.HasHeartrate || x.DeviceWatts) && !s.onDisk(user, x.ID, kindZones) {
		return s.collectRead(ctx, user, x.ID, kindZones, func(ctx context.Context) error {
			_, err := s.activityZones(ctx, user, x.ID, false)
			return err
		})
	}
	return nil
}

// editDay is how long after an activity its user still writes on it: the
// description, private note and perceived exertion show in no list, so its
// detail is read a second time once this has passed.
const editDay = 24 * time.Hour

func endOf(x summaryActivity) time.Time {
	return x.utcStart().Add(time.Duration(x.ElapsedTime) * time.Second)
}

// firstDayDetail says x's stored detail is from its editDay, now over.
func (s *service) firstDayDetail(user string, x summaryActivity) bool {
	at, ok := s.storedAt(user, x.ID, kindDetail)
	over := endOf(x).Add(editDay)
	return ok && at.Before(over) && !s.now().Before(over)
}

// earlyStreams says x's stored streams may be from before it settled: a
// question asked right after the upload stores them at once, and a crop
// since then would leave them next to the cropped detail. A late upload's
// settling is not known any more, so any of the last day count.
func (s *service) earlyStreams(user string, x summaryActivity) bool {
	at, ok := s.storedAt(user, x.ID, kindStreams)
	return ok && (at.Before(endOf(x).Add(settleTime)) || s.now().Sub(at) < editDay)
}

// storedAt is when id's answer of kind was written.
func (s *service) storedAt(user string, id int64, kind string) (time.Time, bool) {
	p, err := s.store.bodyPath(user, id, kind)
	if err != nil {
		return time.Time{}, false
	}
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

var (
	// errCollectStop: the background's budget is spent; the next round goes on.
	errCollectStop = errors.New("background read budget spent")
	// errNothingToKeep: Strava answered that there is nothing to store.
	errNothingToKeep = errors.New("nothing to store")
)

// collectRead makes one read of an activity, unless a recent one failed. An
// error ends the user's round. Strava's refusal about this one activity (a
// 4xx) does not, and is not asked for again within detailTTL; any other
// failure does, and passes over the activity for collectRetry.
func (s *service) collectRead(ctx context.Context, user string, id int64, kind string, f func(context.Context) error) error {
	uc := s.cache(user)
	tried := "tried/" + kind + "/" + strconv.FormatInt(id, 10)
	if v, ok := uc.detail.get(tried, s.now()); ok {
		if until, ok := v.(time.Time); ok && s.now().Before(until) {
			return nil
		}
	}
	if !s.mayCollect(ctx) {
		return errCollectStop
	}
	err := f(ctx)
	if err == nil && !s.onDisk(user, id, kind) {
		// Read but not stored (/data full): reading on would spend the budget
		// on answers nobody keeps.
		err = fmt.Errorf("the %s read was not stored", kind)
	}
	var ae *apiError
	var rl *rateLimitedError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNothingToKeep), errors.As(err, &ae) && ae.status/100 == 4 && ae.path != oauthPath:
		uc.detail.put(tried, s.now().Add(detailTTL), s.now())
		return nil
	case ctx.Err() != nil, ae != nil && ae.path == oauthPath, errors.As(err, &rl), errors.Is(err, errNotConnected), errors.Is(err, errExpired), errors.Is(err, errPermission):
		return err // nothing about this activity
	}
	uc.detail.put(tried, s.now().Add(collectRetry), s.now())
	return err
}
