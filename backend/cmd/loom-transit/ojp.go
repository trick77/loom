package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trick77/ship/kit/ratelimit"
	"github.com/trick77/toolkit/mcpserver"
)

// ojp is the national journey planner's OJP 2.0 interface (CEN/TS 17118): XML
// over POST, one endpoint for place lookups, trips and departure boards.
// Nothing about it leaves this file but the parsed answers.
type ojp struct {
	http      *http.Client
	url       string
	key       string
	userAgent string
	limit     *ratelimit.Limiter
	now       func() time.Time
}

// The free plan allows 50 requests a minute: a burst of 20 on top of 30
// refilled is never more in any one minute. A question takes up to five, and a
// model asks several at once.
const (
	requestsPerMinute = 30
	requestBurst      = 20
	// maxQueue is how long a request past the burst waits for its turn.
	maxQueue = 10 * time.Second
	// maxProviderBody bounds a reply: six trips are some 100 KiB.
	maxProviderBody = 8 << 20
)

var (
	errBusy     = errors.New("too many timetable requests right now, try again in a minute")
	errNotFound = errors.New("nothing found")
)

func newOJP(cfg config, client *http.Client, userAgent string, now func() time.Time) *ojp {
	return &ojp{http: client, url: cfg.ojpURL, key: cfg.ojpKey, userAgent: userAgent, now: now,
		limit: ratelimit.New(ratelimit.Options{Rate: requestsPerMinute / 60.0, Burst: requestBurst, Now: now})}
}

// The answer's parts this sidecar reads. Elements are matched by local name:
// OJP mixes its own namespace with SIRI's.
type ojpDocument struct {
	Delivery struct {
		Errors []ojpError `xml:"ErrorCondition"`
		Places struct {
			Errors  []ojpError  `xml:"ErrorCondition"`
			Results []ojpResult `xml:"PlaceResult"`
		} `xml:"OJPLocationInformationDelivery"`
		Trips struct {
			Errors     []ojpError     `xml:"ErrorCondition"`
			Situations []ojpSituation `xml:"TripResponseContext>Situations>PtSituation"`
			Results    []struct {
				Errors []ojpError `xml:"ErrorCondition"`
				Trip   *ojpTrip   `xml:"Trip"`
			} `xml:"TripResult"`
		} `xml:"OJPTripDelivery"`
		Stops struct {
			Errors     []ojpError     `xml:"ErrorCondition"`
			Situations []ojpSituation `xml:"StopEventResponseContext>Situations>PtSituation"`
			Results    []struct {
				Errors []ojpError `xml:"ErrorCondition"`
				Event  *ojpEvent  `xml:"StopEvent"`
			} `xml:"StopEventResult"`
		} `xml:"OJPStopEventDelivery"`
	} `xml:"OJPResponse>ServiceDelivery"`
}

// ojpError is read as raw XML: the code's element differs per request type
// (TripProblemType, StopEventProblemType, …).
type ojpError struct {
	Raw string `xml:",innerxml"`
}

// ojpText is one text, once per language.
type ojpText []struct {
	Lang string `xml:"lang,attr"`
	Text string `xml:",chardata"`
}

type ojpResult struct {
	StopPlace string `xml:"Place>StopPlace>StopPlaceRef"`
	StopPoint string `xml:"Place>StopPoint>StopPointRef"`
	// Name carries the town after it, "Bern (Bern)"; a stop's and an address's
	// own name are the ones a traveller knows.
	Name          ojpText  `xml:"Place>Name>Text"`
	StopPlaceName ojpText  `xml:"Place>StopPlace>StopPlaceName>Text"`
	StopPointName ojpText  `xml:"Place>StopPoint>StopPointName>Text"`
	AddressName   ojpText  `xml:"Place>Address>Name>Text"`
	Longitude     *float64 `xml:"Place>GeoPosition>Longitude"`
	Latitude      *float64 `xml:"Place>GeoPosition>Latitude"`
	// Probability is how well the name matches, 0 to 1.
	Probability *float64 `xml:"Probability"`
}

// minProbability tells a match from noise: the planner answers any name with
// something. Gibberish scored up to 0.35, a short town with its postcode 0.50.
const minProbability = 0.4

func (r ojpResult) name(lang string) string {
	for _, t := range []ojpText{r.StopPlaceName, r.StopPointName, r.AddressName, r.Name} {
		if name := t.in(lang); name != "" {
			return name
		}
	}
	return ""
}

type ojpTrip struct {
	Duration   string    `xml:"Duration"`
	Start      time.Time `xml:"StartTime"`
	End        time.Time `xml:"EndTime"`
	Transfers  int       `xml:"Transfers"`
	Cancelled  bool      `xml:"Cancelled"`
	Infeasible bool      `xml:"Infeasible"`
	Legs       []ojpLeg  `xml:"Leg"`
	Refs       []string  `xml:"SituationFullRefs>SituationFullRef>SituationNumber"`
}

// ojpLeg is one part of a trip: exactly one of its fields is set.
type ojpLeg struct {
	Timed      *ojpTimedLeg `xml:"TimedLeg"`
	Transfer   *ojpWalk     `xml:"TransferLeg"`
	Continuous *ojpWalk     `xml:"ContinuousLeg"`
}

type ojpTimedLeg struct {
	Board   ojpCall    `xml:"LegBoard"`
	Alight  ojpCall    `xml:"LegAlight"`
	Service ojpService `xml:"Service"`
}

// ojpWalk is a way between or around the rides, on foot unless Mode says so.
type ojpWalk struct {
	End      ojpText `xml:"LegEnd>Name>Text"`
	Duration string  `xml:"Duration"`
	Mode     string  `xml:"Service>PersonalMode"`
}

type ojpCall struct {
	Stop          ojpText  `xml:"StopPointName>Text"`
	PlannedQuay   ojpText  `xml:"PlannedQuay>Text"`
	EstimatedQuay ojpText  `xml:"EstimatedQuay>Text"`
	Arrival       *ojpTime `xml:"ServiceArrival"`
	Departure     *ojpTime `xml:"ServiceDeparture"`
	NotServiced   bool     `xml:"NotServicedStop"`
	NoBoarding    bool     `xml:"NoBoardingAtStop"`
	NoAlighting   bool     `xml:"NoAlightingAtStop"`
	Refs          []string `xml:"SituationFullRefs>SituationFullRef>SituationNumber"`
}

type ojpTime struct {
	Timetabled time.Time  `xml:"TimetabledTime"`
	Estimated  *time.Time `xml:"EstimatedTime"`
}

type ojpService struct {
	Name        ojpText  `xml:"PublishedServiceName>Text"`
	Number      string   `xml:"TrainNumber"`
	Mode        string   `xml:"Mode>PtMode"`
	Origin      ojpText  `xml:"OriginText>Text"`
	Destination ojpText  `xml:"DestinationText>Text"`
	Cancelled   bool     `xml:"Cancelled"`
	Unplanned   bool     `xml:"Unplanned"`
	Infeasible  bool     `xml:"Infeasible"`
	Refs        []string `xml:"SituationFullRefs>SituationFullRef>SituationNumber"`
}

type ojpEvent struct {
	Call    ojpCall    `xml:"ThisCall>CallAtStop"`
	Service ojpService `xml:"Service"`
}

// ojpSituation is one disruption notice. The texts for passengers sit in the
// publishing actions; Summary and Description are SIRI's plain ones, for a
// notice without any.
type ojpSituation struct {
	Number      string      `xml:"SituationNumber"`
	Summary     ojpText     `xml:"Summary"`
	Description ojpText     `xml:"Description"`
	Validity    []ojpPeriod `xml:"ValidityPeriod"`
	Texts       []ojpNotice `xml:"PublishingActions>PublishingAction>PassengerInformationAction>TextualContent"`
}

// ojpPeriod is one time a notice applies, a night of several say; without an
// End it is open.
type ojpPeriod struct {
	Start time.Time  `xml:"StartTime"`
	End   *time.Time `xml:"EndTime"`
}

type ojpNotice struct {
	Summary        ojpText `xml:"SummaryContent>SummaryText"`
	Reason         ojpText `xml:"ReasonContent>ReasonText"`
	Description    ojpText `xml:"DescriptionContent>DescriptionText"`
	Consequence    ojpText `xml:"ConsequenceContent>ConsequenceText"`
	Recommendation ojpText `xml:"RecommendationContent>RecommendationText"`
	Duration       ojpText `xml:"DurationContent>DurationText"`
}

// in is the text in lang, else in German (the language every notice comes
// in), else in whichever is there.
func (t ojpText) in(lang string) string {
	for _, want := range []string{lang, fallbackLanguage} {
		for _, v := range t {
			if base, _, _ := strings.Cut(strings.ToLower(v.Lang), "-"); base == want && strings.TrimSpace(v.Text) != "" {
				return strings.TrimSpace(v.Text)
			}
		}
	}
	for _, v := range t {
		if s := strings.TrimSpace(v.Text); s != "" {
			return s
		}
	}
	return ""
}

// place is where a trip starts or ends: a stop by its reference, or a point.
type place struct {
	name string
	full string // the name with its town, to tell two of a name apart
	// stopPlace or stopPoint is the stop's reference; both empty for an
	// address, a point of interest or coordinates.
	stopPlace string
	stopPoint string
	lat, lon  float64
}

func (p place) isStop() bool { return p.stopPlace != "" || p.stopPoint != "" }

// key names the place in a cache key.
func (p place) key() string {
	if p.isStop() {
		return p.stopPlace + p.stopPoint
	}
	return fmt.Sprintf("%.5f,%.5f", p.lat, p.lon)
}

// ref is the place as a request's PlaceRef. Name is mandatory and ignored.
func (p place) ref() string {
	var ref string
	switch {
	case p.stopPlace != "":
		ref = "<StopPlaceRef>" + escape(p.stopPlace) + "</StopPlaceRef>"
	case p.stopPoint != "":
		ref = "<siri:StopPointRef>" + escape(p.stopPoint) + "</siri:StopPointRef>"
	default:
		ref = fmt.Sprintf("<GeoPosition><siri:Longitude>%.6f</siri:Longitude><siri:Latitude>%.6f</siri:Latitude></GeoPosition>", p.lon, p.lat)
	}
	return "<PlaceRef>" + ref + "<Name><Text>" + escape(p.name) + "</Text></Name></PlaceRef>"
}

// places looks a name up among the given place types, best match first.
func (o *ojp) places(ctx context.Context, name, lang string, types []string) ([]place, error) {
	var restrict strings.Builder
	for _, t := range types {
		restrict.WriteString("<Type>" + t + "</Type>")
	}
	doc, err := o.ask(ctx, lang, "OJPLocationInformationRequest",
		"<InitialInput><Name>"+escape(name)+"</Name></InitialInput><Restrictions>"+restrict.String()+
			"<NumberOfResults>10</NumberOfResults></Restrictions>")
	if err != nil {
		return nil, err
	}
	var out []place
	for _, r := range doc.Delivery.Places.Results {
		if r.Probability != nil && *r.Probability < minProbability {
			continue
		}
		p := place{name: r.name(lang), full: r.Name.in(lang), stopPlace: strings.TrimSpace(r.StopPlace), stopPoint: strings.TrimSpace(r.StopPoint)}
		if r.Latitude != nil && r.Longitude != nil {
			p.lat, p.lon = *r.Latitude, *r.Longitude
		} else if !p.isStop() {
			continue
		}
		if p.name != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		// An error, so the cache keeps no empty answer.
		return nil, noResult(doc.Delivery.Places.Errors, doc.Delivery.Errors)
	}
	return out, nil
}

type tripAnswer struct {
	trips      []ojpTrip
	situations []ojpSituation
}

// trips asks for connections at a time, the departure's or the latest arrival's.
func (o *ojp) trips(ctx context.Context, from, to place, at time.Time, arriveBy bool, n int, lang string) (tripAnswer, error) {
	when := "<DepArrTime>" + stamp(at) + "</DepArrTime>"
	origin, destination := from.ref(), to.ref()
	if arriveBy {
		destination += when
	} else {
		origin += when
	}
	doc, err := o.ask(ctx, lang, "OJPTripRequest", fmt.Sprintf("<Origin>%s</Origin><Destination>%s</Destination>"+
		"<Params><NumberOfResults>%d</NumberOfResults><IncludeTrackSections>false</IncludeTrackSections>"+
		"<IncludeLegProjection>false</IncludeLegProjection><IncludeIntermediateStops>false</IncludeIntermediateStops>"+
		"<UseRealtimeData>explanatory</UseRealtimeData></Params>", origin, destination, n))
	if err != nil {
		return tripAnswer{}, err
	}
	d := doc.Delivery.Trips
	out := tripAnswer{situations: d.Situations}
	errs := [][]ojpError{d.Errors, doc.Delivery.Errors}
	for _, r := range d.Results {
		if r.Trip != nil && len(r.Trip.Legs) > 0 {
			out.trips = append(out.trips, *r.Trip)
		}
		errs = append(errs, r.Errors)
	}
	if len(out.trips) == 0 {
		return tripAnswer{}, noResult(errs...)
	}
	// The planner may send more than asked for: with a latest arrival the last
	// ones to arrive are the best.
	if extra := len(out.trips) - n; extra > 0 && arriveBy {
		slices.SortStableFunc(out.trips, func(a, b ojpTrip) int { return a.End.Compare(b.End) })
		out.trips = out.trips[extra:]
	} else if extra > 0 {
		out.trips = out.trips[:n]
	}
	return out, nil
}

type boardAnswer struct {
	events     []ojpEvent
	situations []ojpSituation
}

// board asks for a stop's departures or arrivals from a time on.
func (o *ojp) board(ctx context.Context, stop place, at time.Time, arrivals bool, n int, lang string) (boardAnswer, error) {
	kind := "departure"
	if arrivals {
		kind = "arrival"
	}
	doc, err := o.ask(ctx, lang, "OJPStopEventRequest", fmt.Sprintf("<Location>%s<DepArrTime>%s</DepArrTime></Location>"+
		"<Params><NumberOfResults>%d</NumberOfResults><StopEventType>%s</StopEventType><IncludePreviousCalls>false</IncludePreviousCalls>"+
		"<IncludeOnwardCalls>false</IncludeOnwardCalls><UseRealtimeData>explanatory</UseRealtimeData></Params>",
		stop.ref(), stamp(at), n, kind))
	if err != nil {
		return boardAnswer{}, err
	}
	d := doc.Delivery.Stops
	out := boardAnswer{situations: d.Situations}
	errs := [][]ojpError{d.Errors, doc.Delivery.Errors}
	for _, r := range d.Results {
		if r.Event != nil {
			out.events = append(out.events, *r.Event)
		}
		errs = append(errs, r.Errors)
	}
	if len(out.events) == 0 {
		return boardAnswer{}, noResult(errs...)
	}
	out.events = out.events[:min(n, len(out.events))]
	return out, nil
}

// turn waits until the plan's limit allows a request, at most maxQueue.
func (o *ojp) turn(ctx context.Context) error {
	for queued := time.Duration(0); ; {
		// One key: the plan's limit is the whole sidecar's.
		ok, wait := o.limit.Take("", 1, 0)
		if ok {
			return nil
		}
		// Never a wait of 0, which would spin.
		wait = max(wait, 50*time.Millisecond)
		if queued += wait; queued > maxQueue {
			return errBusy
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

// ask sends one request and parses the answer.
func (o *ojp) ask(ctx context.Context, lang, kind, body string) (*ojpDocument, error) {
	if err := o.turn(ctx); err != nil {
		return nil, err
	}
	at := "<siri:RequestTimestamp>" + stamp(o.now()) + "</siri:RequestTimestamp>"
	payload := xml.Header + `<OJP xmlns="http://www.vdv.de/ojp" xmlns:siri="http://www.siri.org.uk/siri" version="2.0"><OJPRequest><siri:ServiceRequest>` +
		"<siri:ServiceRequestContext><siri:Language>" + escape(lang) + "</siri:Language></siri:ServiceRequestContext>" + at +
		"<siri:RequestorRef>loom_prod</siri:RequestorRef><" + kind + ">" + at + body + "</" + kind + ">" +
		"</siri:ServiceRequest></OJPRequest></OJP>"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url, strings.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/xml")
	req.Header.Set("Authorization", "Bearer "+o.key)
	req.Header.Set("User-Agent", o.userAgent)
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, errors.New("timetable provider unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errors.New("timetable provider refused the API key (TRANSIT_OJP_KEY)")
	case http.StatusTooManyRequests:
		return nil, errBusy
	default:
		return nil, fmt.Errorf("timetable provider returned %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderBody+1))
	if err != nil {
		return nil, errors.New("timetable provider's answer broke off")
	}
	if len(raw) > maxProviderBody {
		return nil, errors.New("timetable provider's answer is too large")
	}
	doc := &ojpDocument{}
	if err := xml.Unmarshal(raw, doc); err != nil {
		return nil, errors.New("timetable provider sent no readable answer")
	}
	return doc, nil
}

// problemPattern finds an error's code; nothingPattern the codes that answer
// the question: there is nothing.
var (
	problemPattern = regexp.MustCompile(`\b(?:TRIP|STOPEVENT|LOCATION|PLACE)_[A-Z_]+\b`)
	nothingPattern = regexp.MustCompile(`_(?:NO[A-Z]*FOUND|NORESULTS|LOCATIONUNSERVED)$`)
)

// noResult is the error for an answer without results. Only a known code (or
// no error at all) means nothing was found: a failure read as that would have
// the model say no train runs.
func noResult(errs ...[]ojpError) error {
	out := errNotFound
	for _, list := range errs {
		for _, e := range list {
			switch code := problemPattern.FindString(e.Raw); {
			case strings.HasSuffix(code, "DATEOUTOFRANGE"):
				out = fmt.Errorf("%w: the date is outside the timetable", errNotFound)
			case nothingPattern.MatchString(code):
			case code != "":
				return fmt.Errorf("timetable provider reported %s", code)
			default:
				return errors.New("timetable provider reported an error")
			}
		}
	}
	return out
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

func escape(s string) string {
	var b strings.Builder
	// A strings.Builder never fails to write.
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

var durationPattern = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:\d+(?:\.\d+)?S)?)?$`)

// minutes reads an ISO 8601 duration ("PT1H14M"); 0 when it is none.
func minutes(iso string) int {
	m := durationPattern.FindStringSubmatch(strings.TrimSpace(iso))
	if m == nil {
		return 0
	}
	total := 0
	for i, unit := range []int{24 * 60, 60, 1} {
		n := 0
		if _, err := fmt.Sscanf(m[i+1], "%d", &n); err == nil {
			total += n * unit
		}
	}
	return total
}

// clean is a provider's text fit for one line of the answer.
func clean(s string) string { return mcpserver.OneLine(s, maxNoticeRunes) }
