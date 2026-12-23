# Road traffic: the `traffic` contract

loom watches a user's way to work on Swiss motorways. An MCP server named `traffic` tells it the speed along the way and
the incidents on it. The `loom-traffic` sidecar (`backend/cmd/loom-traffic`) serves it; any server answering the same
contract replaces it. loom calls the tools itself, a turn is never offered them: a turn gets loom's own `road_traffic`,
which looks towns up (`geocode`, docs/weather.md; `here`: the town the browser is in, `reverse_geocode`), knows the user's way to work, and asks these two.

## Tools

Answers are JSON in the text content; `route_status` sends its credit in `structuredContent.sources`.

`resolve_route` (`road`, `from_latitude`, `from_longitude`, `to_latitude`, `to_longitude`): the way along a motorway
between two towns.

```json
{"road": "A14", "points": [{"code": "10109", "name": "Verzweigung Rütihof"}, {"code": "10370", "name": "Gisikon-Root"}], "roads": ["A14"]}
```

- `points` is in driving order: the way back is another route. Its codes are the server's own.
- `road` may be left empty: the motorway clearly nearest to both towns. More than one about as near: `road` and `points`
  are empty, `roads` names them.

`route_status` (`points`: the codes): the route now.

```json
{"stations": [{"id": "CH:0541", "ahead": "10370", "speed": 113, "flow": 1140, "at": "2026-12-23T18:45:00Z"}],
 "stationsKnown": true,
 "incidents": [{"id": "s1", "kind": "accident", "from": "Gisikon-Root", "to": "Buchrain", "start": "2026-12-23T18:40:00Z"}],
 "incidentsKnown": true}
```

- `speed` is km/h of cars over all lanes in the route's direction, `flow` cars per hour, `ahead` the point after the station.
- `kind`: `accident`, `closure`, `obstruction`, `breakdown`, `lane` (one lane closed, the road open), `weather`,
  `roadworks` (planned closures too), `queue`; the gravest first. Only what holds now, on the route, in its direction.
- `stationsKnown`, `incidentsKnown` false: that half could not be read, which is not "nothing there". loom goes on with
  the last one known for 10 minutes.

## The sidecar

| Env | Default | |
| --- | --- | --- |
| `TRAFFIC_TOKEN` | | Bearer token, at least 32 characters; unset refuses every call |
| `TRAFFIC_COUNTERS_KEY` | | key for "Road traffic - traffic counters"; unset serves no tool |
| `TRAFFIC_SITUATIONS_KEY` | | key for "Road traffic - traffic situations"; unset: speeds only |
| `TRAFFIC_ADDR` | `:8130` | |
| `TRAFFIC_URL` | the platform's | |

Keys: https://api-manager.opentransportdata.swiss/, one subscription and one credential per service.

## What the provider does (measured 2026-12-23)

- One counters' answer holds the whole country (78 kB packed, a minute's values), so one request serves every user. Plan:
  5 requests a minute, 260,000 in all. Access is granted for six months: a 403 then means "renew".
- Counters and messages are both placed by the TMC location table 9; a counter names the point it stands *before* in its
  direction. `points.csv` is that table's motorways (`points_gen.go`, table from the catalogue's `rds-tmc` dataset).
- About one counter in ten reports an error at any time, and still sends a speed (146 km/h seen).
- `active` does not mean "now": roadworks and a convoy weeks ahead are active. The periods decide.
- Cancelled messages stay for an hour with `cancel`. Others are forgotten: a car broken down on 2 December was still
  active on the 23rd, so an incident without an end is dropped 12 h after its last change (a closure after 7 days).
- Messages: one whole pull a day, then only changes, looking back at most 5 minutes (their rule). After a longer gap the
  sidecar pulls everything again.
- No travel times and no history: loom keeps its own.
- Credit to show: "Federal Roads Office (FEDRO) Traffic Data Platform (TDP)". Raw data must not be passed on.
