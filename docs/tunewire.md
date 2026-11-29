# loom-tunewire: Apple Music

`loom-tunewire` (`backend/cmd/loom-tunewire`, `/loom-tunewire` in image `loom-sidecars`) gives loom two MCP servers:

| loom server | path | tools | who |
|---|---|---|---|
| `tunewire` | `/mcp/library` | `list_playlists`, `get_playlist`, `recently_played`, `new_music`, `new_releases` | `BACKEND_TUNEWIRE_USERS` only, each their own account |
| `applemusic` | `/mcp/catalog` | `search_catalog` (songs, albums, artists with links and cover art) | every user |

Both are best-effort: loom boots without the sidecar and offers the tools while it answers. Both ride only on music
and recommendation turns (`music`, `entertainment_recs`): the catalog was once offered everywhere for links in any
answer, but 90 production days had all its 164 calls in those two categories.

Listening tools (the caller's storefront, all GET):

| tool | reads |
|---|---|
| `recently_played` | `kind=recent`: `/v1/me/recent/played/tracks` (50 newest); `kind=heavy_rotation`: `/v1/me/history/heavy-rotation` |
| `new_music` | `section=recently_added`: `/v1/me/library/recently-added`; `for_you`: `/v1/me/recommendations` plus the New Music Mix's tracks; default both |
| `new_releases` | up to 50 artists, most listened first, then library order (`/v1/me/library/artists?include=catalog`); per artist `/v1/catalog/{sf}/artists/{id}/view/latest-release`, 4 at a time. `days` 1-120 (30); pre-releases always shown |

`new_releases` keeps each artist's latest release in memory for 3 h (at most 1000; catalog data, shared) and each
user's library artist list for 30 min, so a follow-up costs no lookups. Out of time (~20 s), it answers with what it has and says the list is partial.

## What the tools return

Every entry of every result — song, album, playlist, artist, station, track — is a markdown link on its title:
`[Title — Artist](https://music.apple.com/…)`. An entry Apple gave no link for (a library entry without a catalog
match, the user's own files) carries the Apple Music search for its name and artist instead, so no entry is ever a
bare name. The server instructions tell the model to write every name it takes from a result with exactly that link.

`sources` (at most 100) holds only the entries with a link of their own: it is what gives a linked entry its inline
footnote and its drawer card (cover art). `get_playlist` sends the playlist first, then one source per track line of
the part it shows — not the tracks the text budget cut — with the same "Title — Artist" its line writes. A source's
URL equals the URL its link writes, byte for byte (the UI matches the two exactly, so a link escaped as
`%28`/`%29`/`%20` carries the same escaped form in its source). A track Apple has no catalog page for gets the search
for its name and artist and no source, like any other entry without a link of its own. An entry past the cap keeps
its link in the text and loses only the footnote and cover. A long list stops at the text budget with "… and N more
not shown", never with a line cut in half.

`get_playlist` reads a playlist longer than the budget in parts: the closing note names the track number the next call
starts at (`from`), and the header names the tracks each part shows. `list_playlists` cuts the same way and closes with
"… and N more playlists not shown; get_playlist finds any of them by name."

## How it reaches Apple Music

There is no paid Apple developer account, so the sidecar reads the API the way music.apple.com's web player does:

- **Developer token**: a JWT (`iss: AMPWebPlay`) in the player's `/assets/index~<hash>.js`. The sidecar fetches the
  player page, finds the bundle, pulls the token out and renews it a day before it expires, or when a probe without the
  user token shows Apple refusing it. It keeps the token in `/data/state.json` across restarts.
- **User tokens**: each loom user's own `media-user-token` cookie of their signed-in music.apple.com session, pasted
  in loom's settings (Settings → Apple Music). Loom passes it to the sidecar (`PUT /token`) with the signed-in user's
  id (`X-Loom-User`). The sidecar checks it with Apple (`/v1/me/storefront`) before storing it in `/data/state.json`
  (0600) under that user. Loom never stores or logs it.

Every library call carries the caller's loom id (`X-Loom-User`) and reads that user's token only; a call without one
is refused (400), never answered from someone else's account. The header is trusted because only loom holds the
bearer token.

Requests go to `amp-api.music.apple.com` with the web player's `Origin`. Only GET requests exist. This is unofficial:
when Apple changes the page or the API, the sidecar breaks until it is fixed. The developer token's errors name the step
that failed (player page, bundle, no token).

## Setup

In `.env` (see `.env.example`):

```
COMPOSE_PROFILES=tunewire
BACKEND_TUNEWIRE_URL=http://tunewire:8060
BACKEND_TUNEWIRE_TOKEN=<openssl rand -hex 32>
BACKEND_TUNEWIRE_USERS=<loom user ids, comma-separated: the "id" of /api/me>
```

The sidecar's `/data` is the host dir `./tunewire-data` (backed up with `./data`, never inside it: loom mounts `./data`
and must not read the tokens). Create it for uid 65532 before the first start: Docker would create it root-owned, and
the sidecar then refuses to start. `sudo mkdir -p tunewire-data && sudo chown 65532:65532 tunewire-data`. Coming from
the former named volume, migrate it as docs/strava.md, Setup step 3 shows, with `tunewire-data` for `strava-data`.

Only those accounts see the settings section and the playlist tools. Each connects their own Apple Music account:
nothing is shared. An `mcp.json` entry named `tunewire` may replace the endpoint, never these users or the per-user
accounts. A server named `tunewire` or `applemusic` keeps entry links only while the built-in is configured (it
inherits the flag from it); with the sidecar's token unset it must set `"entryLinks": true` and
`"trustInstructions": true` itself.

Then each of them signs in to loom, opens Settings → Apple Music and pastes their own cookie value: music.apple.com →
developer tools → Application (Safari: Storage) → Cookies → `https://music.apple.com` → `media-user-token`.

A `state.json` from before per-user accounts holds one shared token: the sidecar drops it on start, so every listed
user pastes their own once.

## When the cookie expires

Apple doesn't document how long the cookie lasts; expect months. A password change or a lapsed subscription ends it
early. The tools then answer "Apple Music sign-in expired" and the settings section shows *Expired*: paste a new one.
Catalog search keeps working, since it needs only the developer token.

## Sidecar routes

`POST /mcp/library`, `POST /mcp/catalog`, `GET /status[?check=1]`, `PUT /token` and `DELETE /token` need
`Authorization: Bearer <TUNEWIRE_TOKEN>`. `GET /healthz` and `/readyz` are kit's probes: no token, but they answer only
a caller on loopback (the container's own `loom-tunewire healthcheck`), 404 to anyone else.
