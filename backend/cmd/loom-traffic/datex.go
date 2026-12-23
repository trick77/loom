package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// datex is the traffic data platform's DATEX II interface: SOAP over POST,
// one endpoint for the counters, one for the messages, each with its own key.
type datex struct {
	http      *http.Client
	url       string
	keys      map[service]string
	userAgent string
	now       func() time.Time
}

type service struct{ path, action, env string }

const actionBase = "http://opentransportdata.swiss/TDP/Soap_Datex2/Pull/v1/"

var (
	siteTable = service{"/Pull", actionBase + "pullMeasurementSiteTable", "TRAFFIC_COUNTERS_KEY"}
	measured  = service{"/Pull", actionBase + "pullMeasuredData", "TRAFFIC_COUNTERS_KEY"}
	messages  = service{"/TrafficSituations/Pull", actionBase + "pullTrafficMessages", "TRAFFIC_SITUATIONS_KEY"}
)

// maxProviderBody bounds an answer unpacked: the counters' table is 15 MiB.
const maxProviderBody = 64 << 20

var errBusy = errors.New("too many traffic requests right now")

// request is what the platform's own samples send; it reads none of it.
const request = xml.Header + `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body>` +
	`<d2LogicalModel modelBaseVersion="2" xmlns="http://datex2.eu/schema/2/2_0"><exchange>` +
	`<supplierIdentification><country>ch</country><nationalIdentifier>FEDRO</nationalIdentifier></supplierIdentification>` +
	`<subscription><operatingMode>operatingMode1</operatingMode><subscriptionStartTime>2026-01-01T00:00:00Z</subscriptionStartTime>` +
	`<subscriptionState>active</subscriptionState><updateMethod>singleElementUpdate</updateMethod>` +
	`<target><address></address><protocol>http</protocol></target></subscription></exchange></d2LogicalModel>` +
	`</soap:Body></soap:Envelope>`

// pull asks a service and hands every element of the given name to each, one
// at a time: the counters' table as one tree would take 100 MiB.
func (d *datex) pull(ctx context.Context, s service, since time.Time, element string, each func(*node)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url+s.path, strings.NewReader(request))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set("SOAPAction", s.action)
	req.Header.Set("Authorization", "Bearer "+d.keys[s])
	req.Header.Set("User-Agent", d.userAgent)
	if !since.IsZero() {
		req.Header.Set("If-Modified-Since", since.UTC().Format(http.TimeFormat))
	}
	resp, err := d.http.Do(req)
	if err != nil {
		return errors.New("traffic provider unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("traffic provider refused the API key (%s): wrong, or its access has run out", s.env)
	case http.StatusTooManyRequests:
		return errBusy
	default:
		return fmt.Errorf("traffic provider returned %d", resp.StatusCode)
	}
	body := &io.LimitedReader{R: resp.Body, N: maxProviderBody}
	dec, envelope := xml.NewDecoder(body), false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) && envelope {
			return nil
		}
		if err != nil {
			if body.N <= 0 {
				return errors.New("traffic provider's answer is too large")
			}
			return errors.New("traffic provider sent no readable answer")
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		envelope = envelope || start.Name.Local == "Envelope"
		if start.Name.Local == "Fault" {
			return errors.New("traffic provider answered with a fault")
		}
		if start.Name.Local != element {
			continue
		}
		n := &node{}
		if err := dec.DecodeElement(n, &start); err != nil {
			return errors.New("traffic provider sent no readable answer")
		}
		each(n)
	}
}

// node is any element. DATEX II nests the same few values many levels deep,
// differently per record type: they are found by name.
type node struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Text    string     `xml:",chardata"`
	Nodes   []node     `xml:",any"`
}

// kind is the record's xsi:type without its prefix.
func (n *node) kind() string {
	_, name, _ := strings.Cut(n.attr("type"), ":")
	return name
}

func (n *node) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// all is every element below of a name, in document order.
func (n *node) all(name string) []*node {
	var out []*node
	for i := range n.Nodes {
		c := &n.Nodes[i]
		if c.XMLName.Local == name {
			out = append(out, c)
		}
		out = append(out, c.all(name)...)
	}
	return out
}

func (n *node) value(name string) string {
	for _, c := range n.all(name) {
		if v := string(bytes.TrimSpace([]byte(c.Text))); v != "" {
			return v
		}
	}
	return ""
}

// number is 0 when there is none.
func (n *node) number(name string) float64 {
	v, _ := strconv.ParseFloat(n.value(name), 64)
	return v
}

func (n *node) time(name string) time.Time {
	t, _ := time.Parse(time.RFC3339, n.value(name))
	return t
}
