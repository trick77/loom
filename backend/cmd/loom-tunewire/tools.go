package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/trick77/loom/internal/loomuser"
	"github.com/trick77/toolkit/applemusic"
	"github.com/trick77/toolkit/mcpserver"
)

const (
	// maxSources is loom's cap on sources per tool result for an entry-link
	// server: every entry gets its source (the cover in the drawer); past the
	// cap only its link in the text stays.
	maxSources = 100
	// maxNameHits is how many names a miss or an ambiguous match lists.
	maxNameHits  = 30
	defaultLimit = 5
	maxLimit     = 10
	label        = "Apple Music"
)

const (
	msgNotConnected = "Apple Music is not connected: the user can paste their media-user-token in loom's settings (Settings → Apple Music)."
	msgExpired      = "Apple Music sign-in expired: the user needs to paste a new media-user-token in loom's settings (Settings → Apple Music)."
	msgDevRefused   = "Apple Music is unavailable: Apple refused the web player's access token, so loom's Apple Music bridge needs fixing. The user's own sign-in is not the problem."
)

func libraryServer(svc *service, version string) mcpserver.Server {
	return mcpserver.Server{
		Name:       "tunewire",
		Version:    version,
		UserHeader: loomuser.Header,
		Instructions: "The user's own Apple Music library and listening. list_playlists lists their playlists; " +
			"get_playlist reads one playlist's tracks by id or name; recently_played answers \"what have I been " +
			"listening to\"; new_music answers \"what's new for me\" (recently added, Apple's picks, New Music Mix); " +
			"new_releases answers \"anything new from my bands\". Every entry comes as a markdown link on its " +
			"title: wherever you name a song, album, playlist or artist from a result, write it with that link, " +
			"exactly as given.",
		Tools: []mcpserver.Tool{
			{
				Name:     "list_playlists",
				Title:    "List my Apple Music playlists",
				ReadOnly: true, OpenWorld: true,
				Description: "List the user's own Apple Music library playlists: name, id, description, last change.",
				Schema:      mcpserver.ObjectSchema(map[string]any{}),
				Run:         func(ctx context.Context, _ json.RawMessage) mcpserver.Result { return runListPlaylists(ctx, svc) },
			},
			{
				Name:     "get_playlist",
				Title:    "Read an Apple Music playlist",
				ReadOnly: true, OpenWorld: true,
				Description: "Read one of the user's Apple Music library playlists: every track with artist, album " +
					"and length, in playlist order. A long playlist comes in parts: when the answer is cut, call " +
					"again with from set to the track number the closing note names.",
				Schema: mcpserver.ObjectSchema(map[string]any{
					"playlist": map[string]any{"type": "string", "minLength": 1,
						"description": "The playlist's id (p.…) from list_playlists, or its name (case-insensitive, a unique part is enough)."},
					"from": map[string]any{"type": "integer", "minimum": 1, "default": 1,
						"description": "The track number to start at; use it to read on when a long playlist was cut."},
				}, "playlist"),
				Run: func(ctx context.Context, args json.RawMessage) mcpserver.Result {
					return runGetPlaylist(ctx, svc, args)
				},
			},
			{
				Name:     "recently_played",
				Title:    "What I played lately on Apple Music",
				ReadOnly: true, OpenWorld: true,
				Description: "The user's recently played Apple Music tracks, newest first (title, artist, album), or " +
					"with kind heavy_rotation the albums and playlists they played most lately. Use it for \"what have " +
					"I been listening to\".",
				Schema: mcpserver.ObjectSchema(map[string]any{
					"kind": map[string]any{"type": "string", "enum": []string{"recent", "heavy_rotation"}, "default": "recent",
						"description": "recent: the last tracks played. heavy_rotation: what was played most lately."},
				}),
				Run: func(ctx context.Context, args json.RawMessage) mcpserver.Result {
					return runRecentlyPlayed(ctx, svc, args)
				},
			},
			{
				Name:     "new_music",
				Title:    "What's new for me on Apple Music",
				ReadOnly: true, OpenWorld: true,
				Description: "What is new for the user on Apple Music: what they added to their library lately, and " +
					"Apple's personal picks for them with the tracks of their New Music Mix. Use it for \"anything new " +
					"for me\" or \"what should I listen to\".",
				Schema: mcpserver.ObjectSchema(map[string]any{
					"section": map[string]any{"type": "string", "enum": []string{"both", "recently_added", "for_you"}, "default": "both",
						"description": "recently_added: the library's latest additions. for_you: Apple's picks and the New Music Mix. Default both."},
				}),
				Run: func(ctx context.Context, args json.RawMessage) mcpserver.Result {
					return runNewMusic(ctx, svc, args)
				},
			},
			{
				Name:     "new_releases",
				Title:    "New releases from my artists",
				ReadOnly: true, OpenWorld: true,
				Description: "New albums and singles from the user's favourite artists: the artists they listen to " +
					"most and their library's artists, newest first. Use it for \"anything new from my bands\".",
				Schema: mcpserver.ObjectSchema(map[string]any{
					"days": map[string]any{"type": "integer", "minimum": 1, "maximum": maxReleaseDays, "default": defaultReleaseDays,
						"description": "How far back a release may be, in days."},
				}),
				Run: func(ctx context.Context, args json.RawMessage) mcpserver.Result {
					return runNewReleases(ctx, svc, args)
				},
			},
		},
	}
}

func catalogServer(svc *service, version string) mcpserver.Server {
	return mcpserver.Server{
		Name:       "applemusic",
		Version:    version,
		UserHeader: loomuser.Header,
		Instructions: "Search the Apple Music catalog for songs, albums and artists. Every song, album or artist you " +
			"name in an answer gets looked up here and written with the Apple Music link the result gives on its " +
			"title: never a bare name. One search per item (\"title artist\"), several at once.",
		Tools: []mcpserver.Tool{{
			Name:     "search_catalog",
			Title:    "Search Apple Music",
			ReadOnly: true, OpenWorld: true,
			Description: "Search the Apple Music catalog. Returns songs, albums and/or artists with their Apple Music " +
				"links and cover art; keep each link on its title.",
			Schema: mcpserver.ObjectSchema(map[string]any{
				"query": map[string]any{"type": "string", "minLength": 1,
					"description": "What to look for: title, artist, album, or a mix (\"bohemian rhapsody queen\")."},
				"type": map[string]any{"type": "string", "enum": []string{"any", "song", "album", "artist"}, "default": "any",
					"description": "Only this kind of result. Default any."},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxLimit, "default": defaultLimit,
					"description": "Results per kind."},
			}, "query"),
			Run: func(ctx context.Context, args json.RawMessage) mcpserver.Result { return runSearch(ctx, svc, args) },
		}},
	}
}

// failure turns a service error into the text the model reads.
func failure(err error) mcpserver.Result {
	switch {
	case errors.Is(err, errNotConnected):
		return mcpserver.ErrorResult(msgNotConnected)
	case errors.Is(err, errNoUser):
		// loom always names the caller; without one no account is read.
		return mcpserver.ErrorResult("Apple Music library tools need the signed-in loom user; none was given.")
	case errors.Is(err, applemusic.ErrUserTokenExpired):
		return mcpserver.ErrorResult(msgExpired)
	case errors.Is(err, applemusic.ErrDevTokenRefused):
		return mcpserver.ErrorResult(msgDevRefused)
	default:
		return mcpserver.ErrorResult("Apple Music is unavailable right now: " + err.Error())
	}
}

func runListPlaylists(ctx context.Context, svc *service) mcpserver.Result {
	list, truncated, err := svc.Playlists(ctx)
	if err != nil {
		return failure(err)
	}
	if len(list) == 0 {
		return mcpserver.Result{Text: "The user's Apple Music library has no playlists."}
	}
	var b strings.Builder
	if truncated {
		fmt.Fprintf(&b, "Apple Music library playlists (the first %d; the library holds more):\n", len(list))
	} else {
		fmt.Fprintf(&b, "Apple Music library playlists (%d):\n", len(list))
	}
	sources := []mcpserver.Source{}
	for i, p := range list {
		line := "- " + link(p.Name, p.URL()) + " (id " + p.ID + ")"
		if d := mcpserver.OneLine(p.Description, 160); d != "" {
			line += " — " + plain(d)
		}
		if p.LastModified != "" {
			line += " · changed " + plain(day(p.LastModified))
		}
		// The list is read more often than one answer fits: write whole lines
		// and close with the count, never a line cut in half.
		if b.Len()+len(line)+1 > trackTextBudget {
			fmt.Fprintf(&b, "… and %d more playlists not shown; get_playlist finds any of them by name.\n", len(list)-i)
			break
		}
		b.WriteString(line + "\n")
		if len(sources) < maxSources {
			sources = append(sources, playlistSource(p))
		}
	}
	return mcpserver.Result{Text: b.String(), Sources: sources}
}

func playlistSource(p applemusic.Playlist) mcpserver.Source {
	return mcpserver.Source{URL: linkURL(p.URL()), Title: p.Name, Label: label, Snippet: mcpserver.OneLine(p.Description, 200), Image: p.Artwork}
}

// trackSource is a playlist track's entry in the sources: the title its line
// shows and the URL its link writes, so the UI can match the two. Only a track
// with a catalog page of its own becomes one; a search fallback is no
// entry-specific link (the toolkit's Track carries no artwork).
func trackSource(t applemusic.Track) mcpserver.Source {
	return mcpserver.Source{URL: linkURL(t.URL), Title: trackTitle(t), Label: label}
}

// parseFrom reads get_playlist's from: a model writes the track number as a
// JSON number or inside a string ("174"), and both mean the same. It is parsed
// after the playlist, so a bad from never hides a missing playlist and the key
// order in the arguments cannot decide which message comes back.
func parseFrom(raw json.RawMessage) (int, error) {
	s := strings.TrimSpace(string(raw))
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" || s == "null" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f > 1<<31 || f < -(1<<31) || f != float64(int(f)) {
		return 0, errors.New("from must be a whole track number")
	}
	return int(f), nil
}

func runGetPlaylist(ctx context.Context, svc *service, args json.RawMessage) mcpserver.Result {
	var a struct {
		Playlist string          `json:"playlist"`
		From     json.RawMessage `json:"from"`
	}
	err := mcpserver.DecodeArgs(args, &a)
	switch {
	case strings.TrimSpace(a.Playlist) == "":
		return mcpserver.ErrorResult("get_playlist needs a playlist id or name")
	case err != nil:
		return mcpserver.ErrorResult("get_playlist takes playlist (id or name) and from (a whole track number)")
	}
	asked, err := parseFrom(a.From)
	if err != nil {
		return mcpserver.ErrorResult("get_playlist takes playlist (id or name) and from (a whole track number)")
	}
	p, res, ok := findPlaylist(ctx, svc, strings.TrimSpace(a.Playlist))
	if !ok {
		return res
	}
	tracks, truncated, err := svc.PlaylistTracks(ctx, p.ID)
	if err != nil {
		return failure(err)
	}
	total := len(tracks)
	from := max(asked, 1)
	switch {
	case total == 0:
		from = 1
	case from > total && truncated:
		// The library holds more than these: the list is a window, not the
		// playlist's size.
		return mcpserver.ErrorResult(fmt.Sprintf("Only the first %d tracks of playlist %s can be read; from=%d is past them.",
			total, link(p.Name, p.URL()), from))
	case from > total:
		return mcpserver.ErrorResult(fmt.Sprintf("Playlist %s has %s; from=%d is past its end.", link(p.Name, p.URL()), plural(total, "track"), from))
	}
	sf := svc.ownerStorefront(ctx)
	lines := make([]string, 0, total)
	bare := make([]string, 0, total) // the line up to its link, without the detail
	for i, t := range tracks {
		line := fmt.Sprintf("%d. %s", i+1, link(trackTitle(t), trackURL(t, sf)))
		bare = append(bare, line)
		if t.Album != "" {
			line += " · " + plain(t.Album)
		}
		if t.Duration > 0 {
			line += " (" + clock(t.Duration) + ")"
		}
		lines = append(lines, line)
	}
	desc := ""
	if d := mcpserver.OneLine(p.Description, 300); d != "" {
		desc = "\n" + plain(d)
	}
	// The lines come first: the header names the range that fits, which only
	// measuring them tells. The budget is measured with the longest header
	// the range can get — the ranged form, its numbers as wide as the list's,
	// and the "the first N tracks" form — since a cut can switch from one to
	// the other; the slack trackTextBudget keeps below the cap covers the
	// rest.
	widest := max(
		len(playlistHeader(p, from, total, total, truncated)),
		len(playlistHead(p)+fmt.Sprintf("tracks %d–%d of %d (it holds more)", from, total, total)),
	)
	used := widest + len(desc) + 2
	end := from - 1
	for i := from - 1; i < total; i++ {
		if used+len(lines[i])+1 > trackTextBudget {
			break
		}
		used += len(lines[i]) + 1
		end = i + 1
	}
	// One entry always goes out, however little room is left: a cut at from
	// itself would name the same from again, and the caller could never read
	// on. The detail after the link is what goes, cut to what fits on a rune
	// boundary; a line still too long is written whole as long as the answer
	// stays under the server's cap, else it goes without its detail.
	forced := ""
	if end < from && total > 0 {
		if room := trackTextBudget - used - len(bare[from-1]) - 1; room >= 0 {
			detail := strings.TrimPrefix(lines[from-1], bare[from-1])
			forced = bare[from-1] + strings.TrimRight(cutRunes(detail, room), " ·")
		} else if used+len(lines[from-1])+1 < textCap-200 {
			// Not even the link fits the budget: the whole line goes out as
			// long as it and the closing note stay under the cap.
			forced = lines[from-1]
		} else {
			forced = bare[from-1]
		}
		end = from
	}
	var b strings.Builder
	b.WriteString(playlistHeader(p, from, end, total, truncated))
	b.WriteString(desc)
	b.WriteString("\n\n")
	first := from - 1
	if forced != "" {
		b.WriteString(forced + "\n")
		first = from
	}
	for _, line := range lines[first:end] {
		b.WriteString(line + "\n")
	}
	// Stop at the budget and say so, with the call that reads on: a cut
	// mid-list would leave the header claiming tracks the model never saw.
	if end < total {
		fmt.Fprintf(&b, "… and %d more tracks not shown; call get_playlist again with from=%d to read on.\n", total-end, end+1)
	}
	// The playlist first, then one source per track line written in this part:
	// every linked entry gets its footnote and drawer card. The range is the
	// one the text shows ([from-1, end)), not the tracks the budget cut.
	sources := make([]mcpserver.Source, 0, min(end-from+1, maxSources))
	sources = append(sources, playlistSource(p))
	for i := from - 1; i < end && len(sources) < maxSources; i++ {
		if strings.HasPrefix(tracks[i].URL, "https://") {
			sources = append(sources, trackSource(tracks[i]))
		}
	}
	return mcpserver.Result{Text: b.String(), Sources: sources}
}

// cutRunes shortens s to at most n bytes, on a rune boundary.
func cutRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// playlistHead names the playlist and its id.
func playlistHead(p applemusic.Playlist) string {
	return fmt.Sprintf("Playlist %s (id %s), ", link(p.Name, p.URL()), p.ID)
}

// playlistHeader names the playlist and the range of its tracks that follows,
// so the header never claims tracks the text does not hold.
func playlistHeader(p applemusic.Playlist, from, end, total int, truncated bool) string {
	more := ""
	if truncated {
		more = " (it holds more)"
	}
	switch {
	case from > 1 || end < total:
		return playlistHead(p) + fmt.Sprintf("tracks %d–%d of %d%s", from, end, total, more)
	case truncated:
		return playlistHead(p) + fmt.Sprintf("the first %d tracks (it holds more)", total)
	default:
		return playlistHead(p) + fmt.Sprintf("%d tracks", total)
	}
}

// trackTextBudget keeps a list's text under mcpserver's 24 KB cap, with room
// for the closing note.
const trackTextBudget = 22 << 10

// textCap mirrors mcpserver's cap on one tool's text (kit's 24 KiB default):
// a single oversized entry may go out past the budget, but never past this.
const textCap = 24 << 10

// libraryIDPrefix starts every library playlist id (p.…), as list_playlists
// shows them.
const libraryIDPrefix = "p."

// findPlaylist resolves q to a playlist. An id is read directly, without
// paging through the whole library; a name, or an id that is not there, is
// matched against the list. ok false comes with the result to return.
func findPlaylist(ctx context.Context, svc *service, q string) (applemusic.Playlist, mcpserver.Result, bool) {
	if strings.HasPrefix(q, libraryIDPrefix) && !strings.ContainsAny(q, " \t") {
		p, err := svc.Playlist(ctx, q)
		if err == nil {
			return p, mcpserver.Result{}, true
		}
		if !errors.Is(err, applemusic.ErrNotFound) {
			return applemusic.Playlist{}, failure(err), false
		}
	}
	list, truncated, err := svc.Playlists(ctx)
	if err != nil {
		return applemusic.Playlist{}, failure(err), false
	}
	p, miss := resolvePlaylist(list, q)
	if miss != "" {
		if truncated {
			// The playlist may be past the cut, not missing.
			miss = fmt.Sprintf("Only the first %d playlists of the library could be searched, and none matched %q. "+
				"Ask with the playlist's id (p.…) if the user has it. %s", len(list), q, miss)
		}
		return applemusic.Playlist{}, mcpserver.ErrorResult(miss), false
	}
	return p, mcpserver.Result{}, true
}

// resolvePlaylist finds q by id, then exact name, then a unique part of a
// name. miss explains a failure in words the model can act on.
func resolvePlaylist(list []applemusic.Playlist, q string) (applemusic.Playlist, string) {
	for _, p := range list {
		if p.ID == q {
			return p, ""
		}
	}
	lq := strings.ToLower(q)
	var exact, partial []applemusic.Playlist
	for _, p := range list {
		ln := strings.ToLower(p.Name)
		switch {
		case ln == lq:
			exact = append(exact, p)
		case strings.Contains(ln, lq):
			partial = append(partial, p)
		}
	}
	for _, hits := range [][]applemusic.Playlist{exact, partial} {
		switch len(hits) {
		case 0:
			continue
		case 1:
			return hits[0], ""
		default:
			return applemusic.Playlist{}, fmt.Sprintf("%d playlists match %q; call again with one id: %s", len(hits), q, names(hits, true))
		}
	}
	if len(list) == 0 {
		return applemusic.Playlist{}, "The user's Apple Music library has no playlists."
	}
	return applemusic.Playlist{}, fmt.Sprintf("No playlist matches %q. The playlists are: %s", q, names(list, false))
}

func names(list []applemusic.Playlist, withID bool) string {
	parts := make([]string, 0, min(len(list), maxNameHits))
	for i, p := range list {
		if i == maxNameHits {
			parts = append(parts, fmt.Sprintf("… and %d more", len(list)-maxNameHits))
			break
		}
		name := link(p.Name, p.URL())
		if withID {
			name += " (" + p.ID + ")"
		}
		parts = append(parts, name)
	}
	return strings.Join(parts, ", ")
}

func runSearch(ctx context.Context, svc *service, args json.RawMessage) mcpserver.Result {
	var a struct {
		Query string `json:"query"`
		Type  string `json:"type"`
		Limit int    `json:"limit"`
	}
	if err := mcpserver.DecodeArgs(args, &a); err != nil || strings.TrimSpace(a.Query) == "" {
		return mcpserver.ErrorResult("search_catalog needs a query")
	}
	kinds := applemusic.SearchKinds
	switch a.Type {
	case "", "any":
	case "song", "album", "artist":
		kinds = []string{a.Type + "s"}
	default:
		return mcpserver.ErrorResult("type must be any, song, album or artist")
	}
	limit := a.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)
	items, err := svc.Search(ctx, strings.TrimSpace(a.Query), kinds, limit)
	if err != nil {
		return failure(err)
	}
	if len(items) == 0 {
		return mcpserver.Result{Text: fmt.Sprintf("Apple Music (%s storefront) has nothing for %q.", svc.storefront, a.Query)}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Apple Music catalog (%s storefront), results for %q:\n", svc.storefront, a.Query)
	sources := []mcpserver.Source{}
	for _, it := range items {
		title, detail := describe(it)
		fmt.Fprintf(&b, "- %s: %s", it.Kind, link(title, entryURL(it, svc.storefront)))
		if detail != "" {
			b.WriteString(" · " + plain(detail))
		}
		b.WriteByte('\n')
		// A source is the entry's cover in the drawer: only one Apple gave a
		// link of its own has one.
		if strings.HasPrefix(it.URL, "https://") && len(sources) < maxSources {
			sources = append(sources, mcpserver.Source{URL: linkURL(it.URL), Title: title, Label: label, Snippet: it.Kind + snippetTail(detail), Image: it.Artwork})
		}
	}
	return mcpserver.Result{Text: b.String(), Sources: sources}
}

// describe renders a hit as its title line and its details.
func describe(it applemusic.Item) (title, detail string) {
	title = it.Name
	if it.Artist != "" && it.Kind != "artist" {
		title += " — " + it.Artist
	}
	var parts []string
	if it.Album != "" {
		parts = append(parts, it.Album)
	}
	if len(it.Released) >= 4 {
		parts = append(parts, it.Released[:4])
	}
	if it.Duration > 0 {
		parts = append(parts, clock(it.Duration))
	}
	return title, strings.Join(parts, " · ")
}

func snippetTail(detail string) string {
	if detail == "" {
		return ""
	}
	return " · " + detail
}

// day shortens an RFC 3339 timestamp to its date.
func day(ts string) string {
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.Format("2006-01-02")
	}
	return ts
}

func clock(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
