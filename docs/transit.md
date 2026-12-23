# transit: the public transport contract

loom answers questions on Swiss public transport through two MCP tools on the server `transit`: `connections`
(`transit__connections`) and `departures` (`transit__departures`). The `loom-transit` sidecar (`backend/cmd/loom-transit`,
`/loom-transit` in image `loom-sidecars`) serves them with the national journey planner; an `mcp.json` entry named
`transit` replaces the sidecar with any server that answers this contract. loom keeps the policy, never the provider: the
tools are offered on `transit`, `planning` and `local_info` turns (kept by an `mcp.json` override that sets no categories
of its own). A replacement must set `"readOnly": true`: loom does not assume it, since a server of that name may book
tickets.

## Tools

| tool | arguments | answers |
|---|---|---|
| `connections` | `from`, `to` (required), `time`, `arrive_by`, `language`, `max_results` (1-6, default 4) | connections with delays, platforms, transfers, walks, cancellations, disruptions |
| `departures` | `stop` (required), `time`, `arrivals`, `language`, `max_results` (1-30, default 10) | a stop's board, alike |

In a turn whose page can locate, loom also offers `here` for `from` and `to` of `connections`: it asks the browser and
sends the server `latitude,longitude`, three decimals; the model reads `here` only. Not for `departures`: the provider
answers a bare point there with a 400 (keyless endpoint, 2026-12-23). Each start (`from`, `stop` unless
`arrivals`) the user did not name is refused once, so that the model calls again with `here`: it took the home from the
memory otherwise.

`from` and `to` are a stop, an address with its town, a place of interest or `latitude,longitude`; `stop` a stop or
coordinates. The tool looks the name up itself and says what it took it for, with the next matches, unless a place of
exactly that name exists: a separate lookup tool cost a round per place. A name with a number is tried as an address
first, among stops alone its street matches a stop in another town; without an exact match both kinds are looked up. A town
with a word for its station (`Bern HB`, `Bahnhof Olten`, `Lausanne gare`) is the railway station: the planner knows `HB` in Zürich only and read
`Bern HB` as `Muri b. Bern, Hübeliweg`, and calls a main station by the town alone (2026-12-23). A board of `Bern Bahnhof` stays the bus stop, the station named beside it. `time` is Swiss local time (`YYYY-MM-DDTHH:MM`, or
`HH:MM` for today), default now. `language` is `de`, `fr`, `it` or `en`, else `de`.

The answer is text. Disruption notices are listed once, lettered (`[disruption A]`) at each ride they apply to; numbers
are loom's, for sources. A notice the provider ties to no ride is listed apart. The credits come as sources: the
timetable's terms and the footpaths' licence (ODbL) ask for them. Nothing found is a text with an empty `sources` list.

## Provider

OJP 2.0 of opentransportdata.swiss (`https://api.opentransportdata.swiss/ojp20`): XML over POST, a bearer key, free up to
50 requests a minute and 20,000 a day. The sidecar stays under the first (30 a minute, bursts of 20, a short queue past
them) and keeps stops 7 days, live answers 30 seconds (the feed's own interval).

transport.opendata.ch has an MCP server of its own, without a key; it was not used because it has no disruption notices.
Its keyless `/ojp20` speaks the same XML, also without notices: good for a look at the shapes with `TRANSIT_OJP_URL`,
any value as the key.

- `DepArrTime` is always sent: without it the keyless endpoint answers 400.
- A ride or a call names its notices by `SituationFullRefs/SituationFullRef/SituationNumber` (the schema; the provider's
  cookbook does not mention it, live answers do so). A notice repeats its texts per audience and length: the fullest is taken whole.
- A place lookup answers gibberish with places too, only its `Probability` tells (0.35 at most, a real match 0.5 up).
  A postcode does not steer it: `4153 Reinach` and `5734 Reinach` get the same stops, so the answer names the others.
  `Place/Name` has the town behind it (`Bern (Bern)`), so the stop's own name is read. The keyless endpoint has neither.
- A date outside the timetable is a plain `TRIP_NOTRIPFOUND`.
- Real time covers the current operating day only.
- The cookbook documents no errors; the codes read (`TRIP_…`, `STOPEVENT_…`) are the schema's.

## Setup (sidecar)

`.env`:

```sh
BACKEND_TRANSIT_TOKEN=         # openssl rand -hex 32; loom and the sidecar share it; empty: public transport is off
BACKEND_TRANSIT_OJP_KEY=       # free key for OJP 2.0, https://api-manager.opentransportdata.swiss/; empty: no tool
```

`BACKEND_TRANSIT_URL` defaults to `http://transit:8120` in `compose.yaml`; outside compose, unset or `off` keeps public
transport off. Like the weather, a missing token never fails boot: compose starts the sidecar on every install, which
without a token answers its health probe and refuses every call. The sidecar reads `TRANSIT_TOKEN`, `TRANSIT_ADDR`
(`:8120`), `TRANSIT_OJP_KEY` and `TRANSIT_OJP_URL`.
